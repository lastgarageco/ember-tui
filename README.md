# ember-tui

A cross-platform (Linux, macOS, Windows Terminal) terminal UI client for [`nyllon-software/ember`](https://github.com/nyllon-software/ember), built with Go and Bubble Tea.

## Features (v0.1)

- **3-pane layout:**
  - **Left sidebar:** Rooms & DMs with unread indicator (`●`) and mention counts.
  - **Main pane:** Scrollable message history with colored authors, timestamps, and wrapped bodies.
  - **Bottom bar:** Message composer + live connection status (`connected`, `reconnecting`, `demo mode`).
- **Real-time Ember protocol support:**
  - Cookie auth (`__Host-session_token` over HTTPS, `session_token` over HTTP) with same-origin `Origin` header.
  - REST sidebar and user bootstrap (`GET /api/me`, `GET /api/sidebar`).
  - Room WebSocket (`/api/rooms/<id>/socket?visible=1&protocol=5`) for message history (`welcome` / `resumed` with `since` seq), live updates (`message.created`, `message.updated`, `message.deleted`), and sending messages (`message.create` with `<p>...</p>` plain-text markup).
  - Workspace WebSocket (`/api/socket?visible=1`) for live unread/read badges and room changes, with automatic reconnect backoff.
- **Standalone demo mode (`--demo`)** if no workspace URL or token is configured.

## Install

Requires Go 1.23+.

```bash
git clone <this-repo>
cd ember-client
go mod tidy
go build -o ember-tui .
```

Or run directly:

```bash
go run . --demo
```

## Configuration

Create `~/.config/ember-tui/config.toml` (on Windows, `%APPDATA%\ember-tui\config.toml` is also checked):

```toml
workspace_url = "https://your-ember.example.com"
token = "your-session-token-cookie-value"
```

### Getting your session token

Sign in to your Ember workspace in a browser, open DevTools → Application/Storage → Cookies, and copy the value of `__Host-session_token` (or `session_token` on plain HTTP `localhost`).

### Precedence (highest to lowest)

1. CLI flags: `--url`, `--token`, `--config`, `--demo`
2. Environment variables: `EMBER_URL`, `EMBER_TOKEN`, `EMBER_CONFIG`
3. Config file: `~/.config/ember-tui/config.toml`

If neither `workspace_url` nor `token` is set, `ember-tui` falls back to `--demo` mode automatically.

## Controls

| Key | Action |
| --- | --- |
| `Up` / `Down` or `Ctrl+P` / `Ctrl+N` | Switch rooms |
| `Enter` | Send message to active room |
| `PgUp` / `PgDn` (or mouse wheel) | Scroll message history |
| `Esc` or `Ctrl+C` | Quit cleanly |
