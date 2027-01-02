package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"ember-tui/internal/config"
)

// RoomProtocolVersion matches ROOM_PROTOCOL in nyllon-software/ember packages/protocol/src/index.ts.
const RoomProtocolVersion = 5

const (
	pingInterval     = 25 * time.Second
	readTimeout      = 70 * time.Second
	writeTimeout     = 10 * time.Second
	initialBackoff   = 1 * time.Second
	maxBackoff       = 30 * time.Second
	eventBufferSize  = 128
	historyPageLimit = 40
)

// User represents a member, admin, or bot in an Ember workspace.
type User struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Me represents the signed-in user returned by GET /api/me.
type Me struct {
	User
	Administrator bool   `json:"administrator"`
	Theme         string `json:"theme,omitempty"`
}

// Room represents an open, closed, or direct message room from GET /api/sidebar.
type Room struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"` // "open", "closed", or "direct"
	Name         string `json:"name,omitempty"`
	Icon         string `json:"icon,omitempty"`
	Members      []User `json:"members,omitempty"`
	ActiveAt     string `json:"activeAt,omitempty"`
	Unread       bool   `json:"unread"`
	UnreadSince  string `json:"unreadSince,omitempty"`
	UnreadCount  int    `json:"unreadCount,omitempty"`
	MentionCount int    `json:"mentionCount,omitempty"`
	Involvement  string `json:"involvement,omitempty"`
}

// DisplayName formats a room label for the sidebar.
func (r Room) DisplayName(selfID string) string {
	if r.Kind == "direct" {
		names := make([]string, 0, len(r.Members))
		for _, m := range r.Members {
			if m.ID != selfID && m.Name != "" {
				names = append(names, m.Name)
			}
		}
		if len(names) == 0 && len(r.Members) > 0 {
			return r.Members[0].Name + " (you)"
		}
		if len(names) > 0 {
			return strings.Join(names, ", ")
		}
		return "Direct Message"
	}
	return r.Name
}

// IsDirect reports whether the room is a direct message.
func (r Room) IsDirect() bool {
	return r.Kind == "direct"
}

// Sidebar represents the payload returned by GET /api/sidebar.
type Sidebar struct {
	Rooms       []Room   `json:"rooms"`
	SharedOrder []string `json:"sharedOrder"`
	Favorites   struct {
		Rooms   []string `json:"rooms"`
		Version int      `json:"version"`
	} `json:"favorites"`
}

// Message represents a chat message matching packages/protocol/src/index.ts.
type Message struct {
	ID              string     `json:"id"`
	ClientMessageID string     `json:"clientMessageId"`
	RoomID          string     `json:"roomId"`
	Creator         User       `json:"creator"`
	Body            string     `json:"body"`
	PlainText       string     `json:"plainText"`
	CreatedAt       time.Time  `json:"createdAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`
	EditedAt        *time.Time `json:"editedAt"`
	ParentID        string     `json:"parentId,omitempty"`
	AlsoSent        bool       `json:"alsoSent,omitempty"`
	Joined          bool       `json:"joined,omitempty"`
	Deleted         bool       `json:"deleted,omitempty"`
}

// DisplayText returns the best human-readable text for terminal rendering.
func (m Message) DisplayText() string {
	if m.Deleted {
		return "(deleted)"
	}
	if m.Joined {
		return "joined the room"
	}
	if text := strings.TrimSpace(m.PlainText); text != "" {
		return text
	}
	return stripTags(m.Body)
}

// ConnectionState represents the live socket state shown in the status bar.
type ConnectionState string

const (
	StateDisconnected ConnectionState = "disconnected"
	StateConnecting   ConnectionState = "connecting"
	StateConnected    ConnectionState = "connected"
	StateReconnecting ConnectionState = "reconnecting"
	StateDemo         ConnectionState = "demo"
)

// EventKind identifies real-time updates emitted by the client.
type EventKind string

const (
	EventConnState      EventKind = "conn.state"
	EventRoomHistory    EventKind = "room.history"
	EventMessageCreated EventKind = "message.created"
	EventMessageUpdated EventKind = "message.updated"
	EventMessageDeleted EventKind = "message.deleted"
	EventRoomUnread     EventKind = "room.unread"
	EventRoomRead       EventKind = "room.read"
	EventRoomSaved      EventKind = "room.saved"
	EventRoomGone       EventKind = "room.gone"
	EventError          EventKind = "error"
)

// Event carries a live update from Ember WebSockets (or demo mode) to the UI.
type Event struct {
	Kind         EventKind
	ConnState    ConnectionState
	RoomID       string
	Messages     []Message
	Message      Message
	MessageID    string
	DeletedIDs   []string
	Resumed      bool
	HasMore      bool
	Room         *Room
	UnreadCount  int
	MentionCount int
	Err          error
}

// Client talks to an Ember workspace over REST and WebSockets, or serves mock data in demo mode.
type Client struct {
	cfg        config.Config
	httpClient *http.Client
	dialer     *websocket.Dialer

	events chan Event

	ctx    context.Context
	cancel context.CancelFunc

	mu          sync.Mutex
	activeRoom  string
	roomCancel  context.CancelFunc
	roomConn    *websocket.Conn
	roomWriteMu sync.Mutex
	lastSeq     map[string]int64
	started     bool
	demoMe      Me
	demoRooms   []Room
	demoMsgs    map[string][]Message
}

// NewClient constructs a new Ember API client.
func NewClient(cfg config.Config) *Client {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{
		cfg: cfg,
		httpClient: &http.Client{
			Timeout: 15 * time.Second,
		},
		dialer: &websocket.Dialer{
			HandshakeTimeout: 10 * time.Second,
		},
		events:   make(chan Event, eventBufferSize),
		ctx:      ctx,
		cancel:   cancel,
		lastSeq:  make(map[string]int64),
		demoMsgs: make(map[string][]Message),
	}
	if cfg.Demo {
		c.initDemoData()
	}
	return c
}

// IsDemo reports whether the client is running with local mock data.
func (c *Client) IsDemo() bool {
	return c.cfg.Demo
}

// Events returns the read-only channel of live events.
func (c *Client) Events() <-chan Event {
	return c.events
}

// Start begins the workspace WebSocket listener (no-op in demo mode).
func (c *Client) Start() {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return
	}
	c.started = true
	c.mu.Unlock()

	if c.cfg.Demo {
		c.emit(Event{Kind: EventConnState, ConnState: StateDemo})
		return
	}

	go c.runWorkspaceLoop()
}

// Close shuts down all background loops and WebSocket connections.
func (c *Client) Close() {
	c.cancel()
	c.mu.Lock()
	if c.roomCancel != nil {
		c.roomCancel()
		c.roomCancel = nil
	}
	conn := c.roomConn
	c.roomConn = nil
	c.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

func (c *Client) authHeaders() http.Header {
	c.mu.Lock()
	token := c.cfg.Token
	c.mu.Unlock()
	h := make(http.Header)
	origin := c.cfg.Origin()
	h.Set("Origin", origin)
	h.Set("Cookie", c.cfg.CookieName()+"="+token)
	h.Set("Sec-Fetch-Site", "same-origin")
	h.Set("User-Agent", "ember-tui/0.1")
	return h
}

func (c *Client) emit(ev Event) {
	select {
	case c.events <- ev:
	case <-c.ctx.Done():
	default:
		// Drop only if UI is severely stalled so socket reads never deadlock.
	}
}

// Login authenticates with Ember using email and password via POST /api/session.
// On success it stores the returned session token on the client and returns the user and token.
func (c *Client) Login(ctx context.Context, email, password string) (Me, string, error) {
	if c.cfg.Demo {
		return c.demoMe, "demo-token", nil
	}

	payload, err := json.Marshal(map[string]string{
		"emailAddress": email,
		"password":     password,
	})
	if err != nil {
		return Me{}, "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.WorkspaceURL+"/api/session", bytes.NewReader(payload))
	if err != nil {
		return Me{}, "", err
	}
	req.Header.Set("Origin", c.cfg.Origin())
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "ember-tui/0.1")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return Me{}, "", err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated:
		// OK
	case http.StatusUnauthorized:
		return Me{}, "", fmt.Errorf("invalid email or password")
	case http.StatusTooManyRequests:
		return Me{}, "", fmt.Errorf("too many sign-in attempts; please try again later")
	case http.StatusForbidden, http.StatusAccepted:
		return Me{}, "", fmt.Errorf("password sign-in is not available for this account (SSO or Memberful required)")
	default:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return Me{}, "", fmt.Errorf("POST /api/session returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	cookieName := c.cfg.CookieName()
	var token string
	for _, ck := range resp.Cookies() {
		if ck.Name == cookieName && ck.Value != "" {
			token = ck.Value
			break
		}
	}
	if token == "" {
		return Me{}, "", fmt.Errorf("sign-in succeeded but server did not return %s cookie", cookieName)
	}

	var res struct {
		User Me `json:"user"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return Me{}, "", fmt.Errorf("decode session response: %w", err)
	}

	c.mu.Lock()
	c.cfg.Token = token
	c.mu.Unlock()
	return res.User, token, nil
}

// GetMe fetches the currently authenticated user via GET /api/me.
func (c *Client) GetMe(ctx context.Context) (Me, error) {
	if c.cfg.Demo {
		return c.demoMe, nil
	}
	var res struct {
		User Me `json:"user"`
	}
	if err := c.getJSON(ctx, "/api/me", &res); err != nil {
		return Me{}, err
	}
	return res.User, nil
}

// ListRooms fetches the sidebar room list via GET /api/sidebar.
func (c *Client) ListRooms(ctx context.Context) ([]Room, error) {
	if c.cfg.Demo {
		c.mu.Lock()
		defer c.mu.Unlock()
		out := make([]Room, len(c.demoRooms))
		copy(out, c.demoRooms)
		return out, nil
	}

	var sb Sidebar
	if err := c.getJSON(ctx, "/api/sidebar", &sb); err != nil {
		return nil, err
	}

	rooms := make([]Room, 0, len(sb.Rooms))
	for _, r := range sb.Rooms {
		if r.Involvement == "invisible" {
			continue
		}
		rooms = append(rooms, r)
	}
	sortRooms(rooms, sb.Favorites.Rooms, sb.SharedOrder)
	return rooms, nil
}

func sortRooms(rooms []Room, favs, shared []string) {
	rank := make(map[string]int, len(favs)+len(shared))
	for i, id := range favs {
		rank[id] = i
	}
	base := len(favs)
	for i, id := range shared {
		if _, ok := rank[id]; !ok {
			rank[id] = base + i
		}
	}

	sort.SliceStable(rooms, func(i, j int) bool {
		a, b := rooms[i], rooms[j]
		if a.IsDirect() != b.IsDirect() {
			return !a.IsDirect()
		}
		if a.IsDirect() {
			return a.ActiveAt > b.ActiveAt
		}
		ra, oka := rank[a.ID]
		rb, okb := rank[b.ID]
		if oka && okb {
			return ra < rb
		}
		if oka != okb {
			return oka
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
}

func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.WorkspaceURL+path, nil)
	if err != nil {
		return err
	}
	req.Header = c.authHeaders()
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("authentication failed (HTTP %d): check your session token", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("GET %s returned HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// FetchHistory retrieves the latest page of messages for a room.
// Ember serves room message history via the room WebSocket welcome frame, so this opens
// a short-lived socket to read the welcome page.
func (c *Client) FetchHistory(ctx context.Context, roomID string) ([]Message, error) {
	if c.cfg.Demo {
		c.mu.Lock()
		defer c.mu.Unlock()
		msgs := c.demoMsgs[roomID]
		out := make([]Message, len(msgs))
		copy(out, msgs)
		return out, nil
	}

	wsURL := c.cfg.WSURL(fmt.Sprintf("/api/rooms/%s/socket?visible=0&protocol=%d&apart=1", url.PathEscape(roomID), RoomProtocolVersion))
	conn, _, err := c.dialer.DialContext(ctx, wsURL, c.authHeaders())
	if err != nil {
		return nil, fmt.Errorf("dial room %s history: %w", roomID, err)
	}
	defer conn.Close()

	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return nil, fmt.Errorf("read room %s history: %w", roomID, err)
		}
		var env struct {
			Type     string    `json:"type"`
			Messages []Message `json:"messages"`
			Message  string    `json:"message"`
		}
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		switch env.Type {
		case "welcome":
			return env.Messages, nil
		case "error":
			return nil, fmt.Errorf("room %s error: %s", roomID, env.Message)
		}
	}
}

// SwitchRoom connects the live room WebSocket to roomID, closing any previous room socket.
func (c *Client) SwitchRoom(roomID string) {
	if roomID == "" {
		return
	}
	if c.cfg.Demo {
		c.mu.Lock()
		c.activeRoom = roomID
		msgs := make([]Message, len(c.demoMsgs[roomID]))
		copy(msgs, c.demoMsgs[roomID])
		for i := range c.demoRooms {
			if c.demoRooms[i].ID == roomID {
				c.demoRooms[i].Unread = false
				c.demoRooms[i].UnreadCount = 0
				c.demoRooms[i].MentionCount = 0
			}
		}
		c.mu.Unlock()
		c.emit(Event{Kind: EventRoomHistory, RoomID: roomID, Messages: msgs})
		return
	}

	c.mu.Lock()
	if c.roomCancel != nil {
		c.roomCancel()
	}
	oldConn := c.roomConn
	c.roomConn = nil
	c.activeRoom = roomID
	rctx, rcancel := context.WithCancel(c.ctx)
	c.roomCancel = rcancel
	c.mu.Unlock()

	if oldConn != nil {
		_ = oldConn.Close()
	}

	go c.runRoomLoop(rctx, roomID)
}

// SendMessage posts a plain-text message to roomID using Ember's message.create WebSocket frame.
// Plain text is wrapped in a <p>...</p> paragraph with <br> line breaks to match Ember's bodyFromPlainText.
func (c *Client) SendMessage(ctx context.Context, roomID, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	clientMsgID := newClientMessageID()

	if c.cfg.Demo {
		now := time.Now()
		msg := Message{
			ID:              "demo-" + clientMsgID,
			ClientMessageID: clientMsgID,
			RoomID:          roomID,
			Creator:         c.demoMe.User,
			Body:            bodyFromPlainText(text),
			PlainText:       text,
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		c.mu.Lock()
		c.demoMsgs[roomID] = append(c.demoMsgs[roomID], msg)
		c.mu.Unlock()
		c.emit(Event{Kind: EventMessageCreated, RoomID: roomID, Message: msg})
		return nil
	}

	frame := map[string]string{
		"type":            "message.create",
		"clientMessageId": clientMsgID,
		"body":            bodyFromPlainText(text),
	}
	return c.writeRoomFrame(ctx, roomID, frame)
}

// LoadOlder requests up to 40 messages before beforeID in the active room.
func (c *Client) LoadOlder(ctx context.Context, roomID, beforeID string) error {
	if c.cfg.Demo || beforeID == "" {
		return nil
	}
	frame := map[string]any{
		"type":   "history.before",
		"before": beforeID,
		"limit":  historyPageLimit,
	}
	return c.writeRoomFrame(ctx, roomID, frame)
}

func (c *Client) writeRoomFrame(ctx context.Context, roomID string, frame any) error {
	c.mu.Lock()
	active := c.activeRoom
	conn := c.roomConn
	c.mu.Unlock()

	if active != roomID || conn == nil {
		return fmt.Errorf("not connected to room %s", roomID)
	}

	c.roomWriteMu.Lock()
	defer c.roomWriteMu.Unlock()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetWriteDeadline(deadline)
	} else {
		_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	}
	return conn.WriteJSON(frame)
}

func (c *Client) runWorkspaceLoop() {
	backoff := initialBackoff
	first := true
	for c.ctx.Err() == nil {
		if first {
			c.emit(Event{Kind: EventConnState, ConnState: StateConnecting})
			first = false
		} else {
			c.emit(Event{Kind: EventConnState, ConnState: StateReconnecting})
		}

		wsURL := c.cfg.WSURL("/api/socket?visible=1")
		conn, _, err := c.dialer.DialContext(c.ctx, wsURL, c.authHeaders())
		if err != nil {
			c.emit(Event{Kind: EventError, Err: fmt.Errorf("workspace socket: %w", err)})
			if !sleepContext(c.ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}

		backoff = initialBackoff
		c.emit(Event{Kind: EventConnState, ConnState: StateConnected})
		c.serveWorkspaceConn(conn)
		_ = conn.Close()

		if c.ctx.Err() != nil {
			return
		}
		if !sleepContext(c.ctx, backoff) {
			return
		}
		backoff = nextBackoff(backoff)
	}
}

func (c *Client) serveWorkspaceConn(conn *websocket.Conn) {
	var writeMu sync.Mutex
	pingDone := make(chan struct{})
	defer close(pingDone)

	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-pingDone:
				return
			case <-c.ctx.Done():
				return
			case <-ticker.C:
				writeMu.Lock()
				_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
				err := conn.WriteJSON(map[string]string{"type": "ping"})
				writeMu.Unlock()
				if err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()

	for c.ctx.Err() == nil {
		_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		c.handleWorkspaceFrame(data)
	}
}

func (c *Client) handleWorkspaceFrame(data []byte) {
	var base struct {
		Type     string `json:"type"`
		RoomID   string `json:"roomId"`
		Count    int    `json:"count"`
		Mentions int    `json:"mentions"`
		Room     *Room  `json:"room"`
		Message  string `json:"message"`
	}
	if err := json.Unmarshal(data, &base); err != nil {
		return
	}

	switch base.Type {
	case "room.unread":
		c.emit(Event{
			Kind:         EventRoomUnread,
			RoomID:       base.RoomID,
			UnreadCount:  base.Count,
			MentionCount: base.Mentions,
		})
	case "room.read":
		c.emit(Event{Kind: EventRoomRead, RoomID: base.RoomID})
	case "room.saved":
		if base.Room != nil {
			c.emit(Event{Kind: EventRoomSaved, RoomID: base.Room.ID, Room: base.Room})
		}
	case "room.gone":
		c.emit(Event{Kind: EventRoomGone, RoomID: base.RoomID})
	case "error":
		c.emit(Event{Kind: EventError, Err: fmt.Errorf("workspace: %s", base.Message)})
	}
}

func (c *Client) runRoomLoop(ctx context.Context, roomID string) {
	backoff := initialBackoff
	for ctx.Err() == nil {
		c.mu.Lock()
		since := c.lastSeq[roomID]
		c.mu.Unlock()

		path := fmt.Sprintf("/api/rooms/%s/socket?visible=1&protocol=%d", url.PathEscape(roomID), RoomProtocolVersion)
		if since > 0 {
			path += fmt.Sprintf("&since=%d", since)
		}

		conn, _, err := c.dialer.DialContext(ctx, c.cfg.WSURL(path), c.authHeaders())
		if err != nil {
			c.emit(Event{Kind: EventConnState, ConnState: StateReconnecting})
			c.emit(Event{Kind: EventError, RoomID: roomID, Err: fmt.Errorf("room socket: %w", err)})
			if !sleepContext(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}

		c.mu.Lock()
		if ctx.Err() != nil {
			c.mu.Unlock()
			_ = conn.Close()
			return
		}
		c.roomConn = conn
		c.mu.Unlock()

		backoff = initialBackoff
		c.emit(Event{Kind: EventConnState, ConnState: StateConnected})
		c.serveRoomConn(ctx, roomID, conn)

		c.mu.Lock()
		if c.roomConn == conn {
			c.roomConn = nil
		}
		c.mu.Unlock()
		_ = conn.Close()

		if ctx.Err() != nil {
			return
		}
		c.emit(Event{Kind: EventConnState, ConnState: StateReconnecting})
		if !sleepContext(ctx, backoff) {
			return
		}
		backoff = nextBackoff(backoff)
	}
}

func (c *Client) serveRoomConn(ctx context.Context, roomID string, conn *websocket.Conn) {
	pingDone := make(chan struct{})
	defer close(pingDone)

	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-pingDone:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				c.roomWriteMu.Lock()
				_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
				err := conn.WriteJSON(map[string]string{"type": "ping"})
				c.roomWriteMu.Unlock()
				if err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()

	for ctx.Err() == nil {
		_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		c.handleRoomFrame(roomID, data)
	}
}

func (c *Client) handleRoomFrame(roomID string, data []byte) {
	var frame struct {
		Type       string    `json:"type"`
		Seq        int64     `json:"seq"`
		Messages   []Message `json:"messages"`
		Message    *Message  `json:"message"`
		MessageID  string    `json:"messageId"`
		DeletedIDs []string  `json:"deletedIds"`
		HasMore    bool      `json:"hasMore"`
		ErrMessage string    `json:"-"`
	}
	if err := json.Unmarshal(data, &frame); err != nil {
		return
	}

	if frame.Seq > 0 {
		c.mu.Lock()
		if frame.Seq > c.lastSeq[roomID] {
			c.lastSeq[roomID] = frame.Seq
		}
		c.mu.Unlock()
	}

	switch frame.Type {
	case "welcome":
		c.emit(Event{
			Kind:     EventRoomHistory,
			RoomID:   roomID,
			Messages: frame.Messages,
			HasMore:  frame.HasMore,
		})
	case "resumed":
		c.emit(Event{
			Kind:       EventRoomHistory,
			RoomID:     roomID,
			Messages:   frame.Messages,
			DeletedIDs: frame.DeletedIDs,
			Resumed:    true,
		})
	case "history":
		c.emit(Event{
			Kind:     EventRoomHistory,
			RoomID:   roomID,
			Messages: frame.Messages,
			HasMore:  frame.HasMore,
		})
	case "message.created":
		if frame.Message != nil {
			c.emit(Event{Kind: EventMessageCreated, RoomID: roomID, Message: *frame.Message})
		}
	case "message.updated":
		if frame.Message != nil {
			c.emit(Event{Kind: EventMessageUpdated, RoomID: roomID, Message: *frame.Message})
		}
	case "message.deleted":
		c.emit(Event{Kind: EventMessageDeleted, RoomID: roomID, MessageID: frame.MessageID})
	case "error":
		var errFrame struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &errFrame)
		if errFrame.Message != "" {
			c.emit(Event{Kind: EventError, RoomID: roomID, Err: fmt.Errorf("%s", errFrame.Message)})
		}
	}
}

// bodyFromPlainText matches Ember's packages/richtext/src/body.ts bodyFromPlainText.
func bodyFromPlainText(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var b strings.Builder
	b.WriteString("<p>")
	for i, line := range lines {
		if i > 0 {
			b.WriteString("<br>")
		}
		b.WriteString(html.EscapeString(line))
	}
	b.WriteString("</p>")
	return b.String()
}

func stripTags(s string) string {
	s = strings.ReplaceAll(s, "<br>", "\n")
	s = strings.ReplaceAll(s, "<br/>", "\n")
	s = strings.ReplaceAll(s, "<br />", "\n")
	var b strings.Builder
	inTag := false
	for _, r := range s {
		switch r {
		case '<':
			inTag = true
		case '>':
			inTag = false
		default:
			if !inTag {
				b.WriteRune(r)
			}
		}
	}
	return strings.TrimSpace(html.UnescapeString(b.String()))
}

func newClientMessageID() string {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("m-%d", time.Now().UnixNano())
	}
	return "tui-" + hex.EncodeToString(buf[:])
}

func nextBackoff(cur time.Duration) time.Duration {
	n := cur * 2
	if n > maxBackoff {
		return maxBackoff
	}
	return n
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (c *Client) initDemoData() {
	now := time.Now()
	me := User{ID: "u-you", Name: "You"}
	alice := User{ID: "u-alice", Name: "Alice Chen"}
	bob := User{ID: "u-bob", Name: "Bob Martinez"}
	maya := User{ID: "u-maya", Name: "Maya Patel"}
	ember := User{ID: "ember", Name: "Ember"}

	c.demoMe = Me{User: me, Administrator: false}
	c.demoRooms = []Room{
		{ID: "r-general", Kind: "open", Name: "general", Unread: false},
		{ID: "r-engineering", Kind: "open", Name: "engineering", Unread: true, UnreadCount: 2, MentionCount: 1},
		{ID: "r-design", Kind: "closed", Name: "design", Unread: false},
		{ID: "r-dm-alice", Kind: "direct", Members: []User{me, alice}, ActiveAt: now.Add(-4 * time.Minute).Format(time.RFC3339), Unread: true, UnreadCount: 1},
		{ID: "r-dm-bob", Kind: "direct", Members: []User{me, bob}, ActiveAt: now.Add(-40 * time.Minute).Format(time.RFC3339)},
	}

	mk := func(id, roomID string, u User, text string, minsAgo int) Message {
		ts := now.Add(-time.Duration(minsAgo) * time.Minute)
		return Message{
			ID:              id,
			ClientMessageID: id,
			RoomID:          roomID,
			Creator:         u,
			Body:            bodyFromPlainText(text),
			PlainText:       text,
			CreatedAt:       ts,
			UpdatedAt:       ts,
		}
	}

	c.demoMsgs["r-general"] = []Message{
		mk("m1", "r-general", alice, "Morning everyone! Ready for the v0.1 release?", 65),
		mk("m2", "r-general", bob, "Almost there — just wrapping up the WebSocket reconnect tests.", 52),
		mk("m3", "r-general", maya, "Nice! The new dark theme looks super crisp in Windows Terminal too.", 31),
		mk("m4", "r-general", ember, "Welcome to ember-tui demo mode. Switch rooms with Up/Down or Ctrl+P/Ctrl+N, and press Enter to send a message.", 5),
	}
	c.demoMsgs["r-engineering"] = []Message{
		mk("e1", "r-engineering", bob, "Matched protocol revision 5 for /api/rooms/<id>/socket.", 24),
		mk("e2", "r-engineering", alice, "Awesome. Did you include the Origin header on the upgrade handshake?", 16),
		mk("e3", "r-engineering", bob, "Yep! Ember checks Origin strictly in isSameOriginUpgrade and uses __Host-session_token on HTTPS.", 11),
		mk("e4", "r-engineering", maya, "@You want to review the PR after standup?", 3),
	}
	c.demoMsgs["r-design"] = []Message{
		mk("d1", "r-design", maya, "Thinking a 3-pane layout: compact sidebar, clean scrollable history, and status bar anchored at the bottom.", 180),
		mk("d2", "r-design", alice, "Agreed. Keeping unread dots subtle and timestamps muted makes scanning way easier.", 155),
	}
	c.demoMsgs["r-dm-alice"] = []Message{
		mk("a1", "r-dm-alice", alice, "Hey! Thanks for trying out ember-tui.", 4),
	}
	c.demoMsgs["r-dm-bob"] = []Message{
		mk("b1", "r-dm-bob", bob, "Ping me when you have your session cookie configured and we can test against staging.", 40),
		mk("b2", "r-dm-bob", me, "Will do!", 38),
	}
}
