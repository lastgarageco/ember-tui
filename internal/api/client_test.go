package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"ember-tui/internal/config"
)

func TestBodyFromPlainText(t *testing.T) {
	got := bodyFromPlainText("Hello <world>\nLine 2 & 3")
	want := "<p>Hello &lt;world&gt;<br>Line 2 &amp; 3</p>"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestDemoFlow(t *testing.T) {
	c := NewClient(config.Config{Demo: true})
	defer c.Close()
	c.Start()

	rooms, err := c.ListRooms(context.Background())
	if err != nil || len(rooms) == 0 {
		t.Fatalf("expected demo rooms, got %d err=%v", len(rooms), err)
	}
	c.SwitchRoom(rooms[0].ID)

	if err := c.SendMessage(context.Background(), rooms[0].ID, "hi demo"); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}

	var sawHistory, sawMsg bool
	deadline := time.After(2 * time.Second)
	for !(sawHistory && sawMsg) {
		select {
		case ev := <-c.Events():
			if ev.Kind == EventRoomHistory && len(ev.Messages) > 0 {
				sawHistory = true
			}
			if ev.Kind == EventMessageCreated && ev.Message.PlainText == "hi demo" {
				sawMsg = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for demo events (history=%v msg=%v)", sawHistory, sawMsg)
		}
	}
}

func TestLiveRESTAndWebSocketProtocol(t *testing.T) {
	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool { return true },
	}
	receivedMsg := make(chan map[string]string, 1)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != srv.URL {
			t.Errorf("missing/wrong Origin header: %q", r.Header.Get("Origin"))
		}
		cookie, err := r.Cookie("session_token")
		if err != nil || cookie.Value != "tok123" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		switch r.URL.Path {
		case "/api/me":
			_ = json.NewEncoder(w).Encode(Me{User: User{ID: "u1", Name: "Alice"}})
		case "/api/sidebar":
			_ = json.NewEncoder(w).Encode(Sidebar{
				Rooms: []Room{{ID: "r1", Kind: "open", Name: "general"}},
			})
		case "/api/rooms/r1/socket":
			if r.URL.Query().Get("protocol") != "5" {
				t.Errorf("expected protocol=5, got %q", r.URL.Query().Get("protocol"))
			}
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			_ = conn.WriteJSON(map[string]any{
				"type": "welcome",
				"seq":  1,
				"messages": []Message{{
					ID:        "m1",
					RoomID:    "r1",
					Creator:   User{ID: "u2", Name: "Bob"},
					PlainText: "Welcome to Ember",
					CreatedAt: time.Now(),
				}},
			})
			for {
				var frame map[string]string
				if err := conn.ReadJSON(&frame); err != nil {
					return
				}
				if frame["type"] == "message.create" {
					receivedMsg <- frame
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := config.Config{WorkspaceURL: srv.URL, Token: "tok123"}
	c := NewClient(cfg)
	defer c.Close()

	me, err := c.GetMe(context.Background())
	if err != nil || me.Name != "Alice" {
		t.Fatalf("GetMe: %+v err=%v", me, err)
	}
	rooms, err := c.ListRooms(context.Background())
	if err != nil || len(rooms) != 1 || rooms[0].Name != "general" {
		t.Fatalf("ListRooms: %+v err=%v", rooms, err)
	}

	c.SwitchRoom("r1")
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-c.Events():
			if ev.Kind == EventRoomHistory && len(ev.Messages) == 1 {
				if err := c.SendMessage(context.Background(), "r1", "hello live"); err != nil {
					t.Fatalf("SendMessage: %v", err)
				}
				goto waitSent
			}
		case <-deadline:
			t.Fatal("timed out waiting for room welcome")
		}
	}

waitSent:
	select {
	case frame := <-receivedMsg:
		if !strings.Contains(frame["body"], "<p>hello live</p>") {
			t.Fatalf("unexpected message body: %q", frame["body"])
		}
	case <-deadline:
		t.Fatal("timed out waiting for message.create frame")
	}
}
