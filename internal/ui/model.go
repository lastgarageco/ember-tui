package ui

import (
	"context"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"ember-tui/internal/api"
)

const (
	minWidth        = 50
	minHeight       = 12
	defaultSidebarW = 26
)

var (
	// Ember-inspired cross-platform palette.
	colorEmber   = lipgloss.Color("#F97316")
	colorAmber   = lipgloss.Color("#FBBF24")
	colorGreen   = lipgloss.Color("#22C55E")
	colorRed     = lipgloss.Color("#EF4444")
	colorMuted   = lipgloss.Color("#6B7280")
	colorSubtle  = lipgloss.Color("#9CA3AF")
	colorBorder  = lipgloss.Color("#374151")
	colorActive  = lipgloss.Color("#1F2937")
	colorText    = lipgloss.Color("#F3F4F6")
	authorColors = []lipgloss.Color{
		lipgloss.Color("#FB923C"),
		lipgloss.Color("#38BDF8"),
		lipgloss.Color("#A78BFA"),
		lipgloss.Color("#34D399"),
		lipgloss.Color("#F472B6"),
		lipgloss.Color("#FACC15"),
	}

	titleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorEmber)

	demoBadgeStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAmber)

	sectionLabelStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorMuted)

	roomItemStyle = lipgloss.NewStyle().
			Foreground(colorSubtle)

	roomActiveStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorText).
			Background(colorActive)

	unreadDotStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorEmber)

	mentionBadgeStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorRed)

	timestampStyle = lipgloss.NewStyle().
			Foreground(colorMuted)

	bodyStyle = lipgloss.NewStyle().
			Foreground(colorText)

	errorStyle = lipgloss.NewStyle().
			Foreground(colorRed)

	hintStyle = lipgloss.NewStyle().
			Foreground(colorMuted)

	headerStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorText)
)

// Internal Bubble Tea messages.
type apiEventMsg struct {
	event api.Event
}

type sendResultMsg struct {
	err error
}

// Model is the 3-pane Bubble Tea UI for Ember.
type Model struct {
	client   *api.Client
	me       api.Me
	rooms    []api.Room
	selected int

	messages map[string][]api.Message
	conn     api.ConnectionState
	lastErr  string

	viewport viewport.Model
	input    textinput.Model

	width  int
	height int
	ready  bool
}

// New creates a new Bubble Tea model initialized with the current user and room list.
func New(client *api.Client, me api.Me, rooms []api.Room) Model {
	ti := textinput.New()
	ti.Placeholder = "Type a message..."
	ti.CharLimit = 4000
	ti.Prompt = "> "
	ti.PromptStyle = lipgloss.NewStyle().Foreground(colorEmber).Bold(true)
	ti.Focus()

	vp := viewport.New(0, 0)
	vp.MouseWheelEnabled = true

	conn := api.StateConnecting
	if client.IsDemo() {
		conn = api.StateDemo
	}

	m := Model{
		client:   client,
		me:       me,
		rooms:    rooms,
		messages: make(map[string][]api.Message),
		conn:     conn,
		viewport: vp,
		input:    ti,
	}
	m.updatePlaceholder()
	return m
}

// Init starts the API WebSocket loops, opens the first room, and begins listening for events.
func (m Model) Init() tea.Cmd {
	m.client.Start()
	cmds := []tea.Cmd{
		textinput.Blink,
		waitForEvent(m.client.Events()),
	}
	if len(m.rooms) > 0 {
		m.client.SwitchRoom(m.rooms[0].ID)
	}
	return tea.Batch(cmds...)
}

func waitForEvent(ch <-chan api.Event) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return nil
		}
		return apiEventMsg{event: ev}
	}
}

func sendMsgCmd(client *api.Client, roomID, text string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return sendResultMsg{err: client.SendMessage(ctx, roomID, text)}
	}
}

// Update handles keyboard input, window resizes, and live API events.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.ready = true
		m.resize()
		m.renderHistory(true)
		return m, nil

	case tea.KeyMsg:
		switch msg.Type {
		case tea.KeyCtrlC, tea.KeyEsc:
			m.client.Close()
			return m, tea.Quit

		case tea.KeyUp, tea.KeyCtrlP:
			if m.moveSelection(-1) {
				m.renderHistory(true)
			}
			return m, nil

		case tea.KeyDown, tea.KeyCtrlN:
			if m.moveSelection(1) {
				m.renderHistory(true)
			}
			return m, nil

		case tea.KeyPgUp:
			m.viewport.ViewUp()
			return m, nil

		case tea.KeyPgDown:
			m.viewport.ViewDown()
			return m, nil

		case tea.KeyEnter:
			text := strings.TrimSpace(m.input.Value())
			if text != "" && len(m.rooms) > 0 {
				roomID := m.rooms[m.selected].ID
				m.input.SetValue("")
				m.lastErr = ""
				cmds = append(cmds, sendMsgCmd(m.client, roomID, text))
			}
			return m, tea.Batch(cmds...)
		}

		var tiCmd tea.Cmd
		m.input, tiCmd = m.input.Update(msg)
		cmds = append(cmds, tiCmd)
		return m, tea.Batch(cmds...)

	case tea.MouseMsg:
		var vpCmd tea.Cmd
		m.viewport, vpCmd = m.viewport.Update(msg)
		return m, vpCmd

	case sendResultMsg:
		if msg.err != nil {
			m.lastErr = msg.err.Error()
		}
		return m, nil

	case apiEventMsg:
		m.handleEvent(msg.event)
		cmds = append(cmds, waitForEvent(m.client.Events()))
		return m, tea.Batch(cmds...)
	}

	return m, tea.Batch(cmds...)
}

func (m *Model) moveSelection(delta int) bool {
	if len(m.rooms) == 0 {
		return false
	}
	next := m.selected + delta
	if next < 0 {
		next = len(m.rooms) - 1
	} else if next >= len(m.rooms) {
		next = 0
	}
	if next == m.selected {
		return false
	}
	m.selected = next
	m.rooms[m.selected].Unread = false
	m.rooms[m.selected].UnreadCount = 0
	m.rooms[m.selected].MentionCount = 0
	m.lastErr = ""
	m.updatePlaceholder()
	m.client.SwitchRoom(m.rooms[m.selected].ID)
	return true
}

func (m *Model) handleEvent(ev api.Event) {
	switch ev.Kind {
	case api.EventConnState:
		m.conn = ev.ConnState

	case api.EventRoomHistory:
		atBottom := m.viewport.AtBottom()
		if ev.Resumed {
			existing := m.messages[ev.RoomID]
			del := make(map[string]bool, len(ev.DeletedIDs))
			for _, id := range ev.DeletedIDs {
				del[id] = true
			}
			merged := make([]api.Message, 0, len(existing)+len(ev.Messages))
			byID := make(map[string]int, len(existing))
			for _, msg := range existing {
				if del[msg.ID] {
					continue
				}
				byID[msg.ID] = len(merged)
				merged = append(merged, msg)
			}
			for _, msg := range ev.Messages {
				if idx, ok := byID[msg.ID]; ok {
					merged[idx] = msg
				} else {
					byID[msg.ID] = len(merged)
					merged = append(merged, msg)
				}
			}
			m.messages[ev.RoomID] = merged
		} else {
			m.messages[ev.RoomID] = ev.Messages
		}
		if m.isActiveRoom(ev.RoomID) {
			m.renderHistory(atBottom || !ev.Resumed)
		}

	case api.EventMessageCreated:
		atBottom := m.viewport.AtBottom()
		list := m.messages[ev.RoomID]
		replaced := false
		for i := range list {
			if list[i].ID == ev.Message.ID || (ev.Message.ClientMessageID != "" && list[i].ClientMessageID == ev.Message.ClientMessageID) {
				list[i] = ev.Message
				replaced = true
				break
			}
		}
		if !replaced {
			list = append(list, ev.Message)
		}
		m.messages[ev.RoomID] = list
		if m.isActiveRoom(ev.RoomID) {
			m.renderHistory(atBottom)
		}

	case api.EventMessageUpdated:
		list := m.messages[ev.RoomID]
		for i := range list {
			if list[i].ID == ev.Message.ID {
				list[i] = ev.Message
				break
			}
		}
		m.messages[ev.RoomID] = list
		if m.isActiveRoom(ev.RoomID) {
			m.renderHistory(m.viewport.AtBottom())
		}

	case api.EventMessageDeleted:
		list := m.messages[ev.RoomID]
		for i := range list {
			if list[i].ID == ev.MessageID {
				list[i].Deleted = true
				break
			}
		}
		m.messages[ev.RoomID] = list
		if m.isActiveRoom(ev.RoomID) {
			m.renderHistory(false)
		}

	case api.EventRoomUnread:
		if m.isActiveRoom(ev.RoomID) {
			return
		}
		for i := range m.rooms {
			if m.rooms[i].ID == ev.RoomID {
				m.rooms[i].Unread = true
				if ev.UnreadCount > 0 {
					m.rooms[i].UnreadCount = ev.UnreadCount
				}
				if ev.MentionCount > 0 {
					m.rooms[i].MentionCount = ev.MentionCount
				}
				break
			}
		}

	case api.EventRoomRead:
		for i := range m.rooms {
			if m.rooms[i].ID == ev.RoomID {
				m.rooms[i].Unread = false
				m.rooms[i].UnreadCount = 0
				m.rooms[i].MentionCount = 0
				break
			}
		}

	case api.EventRoomSaved:
		if ev.Room == nil {
			return
		}
		found := false
		for i := range m.rooms {
			if m.rooms[i].ID == ev.Room.ID {
				r := *ev.Room
				r.Unread = m.rooms[i].Unread
				r.UnreadCount = m.rooms[i].UnreadCount
				r.MentionCount = m.rooms[i].MentionCount
				m.rooms[i] = r
				found = true
				break
			}
		}
		if !found {
			m.rooms = append(m.rooms, *ev.Room)
		}
		m.updatePlaceholder()

	case api.EventRoomGone:
		for i := range m.rooms {
			if m.rooms[i].ID == ev.RoomID {
				m.rooms = append(m.rooms[:i], m.rooms[i+1:]...)
				if m.selected >= len(m.rooms) && len(m.rooms) > 0 {
					m.selected = len(m.rooms) - 1
					m.client.SwitchRoom(m.rooms[m.selected].ID)
				}
				break
			}
		}
		m.updatePlaceholder()

	case api.EventError:
		if ev.Err != nil {
			m.lastErr = ev.Err.Error()
		}
	}
}

func (m *Model) isActiveRoom(roomID string) bool {
	return len(m.rooms) > 0 && m.rooms[m.selected].ID == roomID
}

func (m *Model) updatePlaceholder() {
	if len(m.rooms) == 0 {
		m.input.Placeholder = "No rooms available"
		return
	}
	r := m.rooms[m.selected]
	prefix := "#"
	if r.IsDirect() {
		prefix = "@"
	}
	m.input.Placeholder = fmt.Sprintf("Message %s%s...", prefix, r.DisplayName(m.me.ID))
}

func (m *Model) layoutDims() (sidebarW, mainW, topH, bottomH int) {
	w := m.width
	h := m.height
	if w < minWidth {
		w = minWidth
	}
	if h < minHeight {
		h = minHeight
	}
	sidebarW = defaultSidebarW
	if w < 72 {
		sidebarW = 20
	}
	// Each pane has 2 columns for left+right border.
	mainW = w - sidebarW - 4
	if mainW < 20 {
		mainW = 20
	}
	bottomH = 4 // border (2) + input line (1) + status line (1)
	topH = h - bottomH
	if topH < 6 {
		topH = 6
	}
	return sidebarW, mainW, topH, bottomH
}

func (m *Model) resize() {
	_, mainW, topH, _ := m.layoutDims()
	// Inside main pane: 1 header line + 1 divider line + viewport.
	vpH := topH - 4
	if vpH < 1 {
		vpH = 1
	}
	m.viewport.Width = mainW - 2
	m.viewport.Height = vpH
	m.input.Width = m.width - 6
	if m.input.Width < 10 {
		m.input.Width = 10
	}
}

func (m *Model) renderHistory(scrollToBottom bool) {
	if len(m.rooms) == 0 {
		m.viewport.SetContent(hintStyle.Render("No rooms found in this workspace."))
		return
	}
	room := m.rooms[m.selected]
	msgs := m.messages[room.ID]
	if len(msgs) == 0 {
		m.viewport.SetContent(hintStyle.Render("No messages yet. Say hello!"))
		return
	}

	wrapW := m.viewport.Width
	if wrapW < 10 {
		wrapW = 10
	}

	today := time.Now().Local().Format("2006-01-02")
	var b strings.Builder
	for i, msg := range msgs {
		if i > 0 {
			b.WriteByte('\n')
		}
		author := msg.Creator.Name
		if author == "" {
			author = "Unknown"
		}
		authorStr := lipgloss.NewStyle().
			Bold(true).
			Foreground(colorForUser(msg.Creator.ID, author)).
			Render(author)

		ts := msg.CreatedAt.Local()
		tsFormat := "15:04"
		if ts.Format("2006-01-02") != today {
			tsFormat = "Jan 02 15:04"
		}
		tsStr := timestampStyle.Render(ts.Format(tsFormat))

		header := fmt.Sprintf("%s  %s", authorStr, tsStr)
		if msg.EditedAt != nil {
			header += " " + timestampStyle.Render("(edited)")
		}
		b.WriteString(header)
		b.WriteByte('\n')

		text := msg.DisplayText()
		wrapped := lipgloss.NewStyle().Width(wrapW).Render(bodyStyle.Render(text))
		b.WriteString(wrapped)
		b.WriteByte('\n')
	}

	m.viewport.SetContent(strings.TrimRight(b.String(), "\n"))
	if scrollToBottom {
		m.viewport.GotoBottom()
	}
}

// View renders the 3-pane layout: sidebar | main history | bottom composer + status bar.
func (m Model) View() string {
	if !m.ready {
		return "Starting ember-tui..."
	}

	sidebarW, mainW, topH, _ := m.layoutDims()
	innerH := topH - 2

	sidebar := m.renderSidebar(sidebarW, innerH)
	mainPane := m.renderMain(mainW, innerH)
	topRow := lipgloss.JoinHorizontal(lipgloss.Top, sidebar, mainPane)
	bottomBar := m.renderBottomBar(sidebarW + mainW + 2)

	return lipgloss.JoinVertical(lipgloss.Left, topRow, bottomBar)
}

func (m Model) renderSidebar(w, h int) string {
	var lines []string
	brand := titleStyle.Render("EMBER")
	if m.client.IsDemo() {
		brand += " " + demoBadgeStyle.Render("DEMO")
	}
	lines = append(lines, brand)
	lines = append(lines, hintStyle.Render(strings.Repeat("─", max(1, w-2))))

	hasRooms := false
	hasDMs := false
	for _, r := range m.rooms {
		if r.IsDirect() {
			hasDMs = true
		} else {
			hasRooms = true
		}
	}

	if hasRooms {
		lines = append(lines, sectionLabelStyle.Render("ROOMS"))
		for i, r := range m.rooms {
			if r.IsDirect() {
				continue
			}
			lines = append(lines, m.formatRoomRow(i, r, w-2))
		}
	}

	if hasDMs {
		if hasRooms {
			lines = append(lines, "")
		}
		lines = append(lines, sectionLabelStyle.Render("DIRECT MESSAGES"))
		for i, r := range m.rooms {
			if !r.IsDirect() {
				continue
			}
			lines = append(lines, m.formatRoomRow(i, r, w-2))
		}
	}

	if len(m.rooms) == 0 {
		lines = append(lines, hintStyle.Render("(no rooms)"))
	}

	content := strings.Join(lines, "\n")
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colorBorder).
		Width(w).
		Height(h).
		Padding(0, 1).
		Render(content)
}

func (m Model) formatRoomRow(idx int, r api.Room, maxW int) string {
	prefix := "# "
	if r.IsDirect() {
		prefix = "@ "
	} else if r.Kind == "closed" {
		prefix = "· "
	}

	indicator := ""
	indicatorW := 0
	if r.MentionCount > 0 {
		indicator = " " + mentionBadgeStyle.Render(fmt.Sprintf("(%d)", r.MentionCount))
		indicatorW = len(fmt.Sprintf(" (%d)", r.MentionCount))
	} else if r.Unread {
		indicator = " " + unreadDotStyle.Render("●")
		indicatorW = 2
	}

	name := r.DisplayName(m.me.ID)
	avail := maxW - len(prefix) - indicatorW - 1
	if avail < 4 {
		avail = 4
	}
	if len(name) > avail {
		name = name[:avail-1] + "…"
	}

	label := prefix + name
	if idx == m.selected {
		return roomActiveStyle.Width(maxW).Render(label + indicator)
	}
	if r.Unread {
		return lipgloss.NewStyle().Bold(true).Foreground(colorText).Render(label) + indicator
	}
	return roomItemStyle.Render(label) + indicator
}

func (m Model) renderMain(w, h int) string {
	var title string
	if len(m.rooms) > 0 {
		r := m.rooms[m.selected]
		prefix := "#"
		if r.IsDirect() {
			prefix = "@"
		}
		count := len(m.messages[r.ID])
		title = headerStyle.Render(prefix+r.DisplayName(m.me.ID)) +
			"  " + hintStyle.Render(fmt.Sprintf("%d messages", count))
	} else {
		title = headerStyle.Render("Ember")
	}
	divider := hintStyle.Render(strings.Repeat("─", max(1, w-2)))

	content := lipgloss.JoinVertical(lipgloss.Left, title, divider, m.viewport.View())
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colorBorder).
		Width(w).
		Height(h).
		Padding(0, 1).
		Render(content)
}

func (m Model) renderBottomBar(w int) string {
	status := m.renderStatusIndicator()
	if m.lastErr != "" {
		errTxt := m.lastErr
		if len(errTxt) > 60 {
			errTxt = errTxt[:59] + "…"
		}
		status += "  " + errorStyle.Render("err: "+errTxt)
	} else {
		status += "  " + hintStyle.Render("↑/↓ or Ctrl+P/N switch • Enter send • PgUp/PgDn scroll • Esc/Ctrl+C quit")
	}

	content := lipgloss.JoinVertical(lipgloss.Left, m.input.View(), status)
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colorBorder).
		Width(w).
		Padding(0, 1).
		Render(content)
}

func (m Model) renderStatusIndicator() string {
	switch m.conn {
	case api.StateConnected:
		return lipgloss.NewStyle().Foreground(colorGreen).Bold(true).Render("● connected")
	case api.StateReconnecting:
		return lipgloss.NewStyle().Foreground(colorAmber).Bold(true).Render("◐ reconnecting")
	case api.StateConnecting:
		return lipgloss.NewStyle().Foreground(colorAmber).Render("◌ connecting")
	case api.StateDemo:
		return lipgloss.NewStyle().Foreground(colorAmber).Bold(true).Render("○ demo mode")
	default:
		return lipgloss.NewStyle().Foreground(colorRed).Render("○ disconnected")
	}
}

func colorForUser(id, name string) lipgloss.Color {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id + name))
	return authorColors[int(h.Sum32())%len(authorColors)]
}
