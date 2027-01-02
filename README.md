# ember-tui

A cross-platform (Linux, macOS, Windows Terminal) terminal UI client for [`nyllon-software/ember`](https://github.com/nyllon-software/ember), built with Go and Bubble Tea.

## Features (v0.1)

- **3-pane layout:**
  - **Left sidebar:** Rooms & DMs with unread indicator (`●`) and mention counts.
  - **Main pane:** Scrollable message history with colored authors, timestamps, and wrapped bodies.
  - **Bottom bar:** Message composer + live connection status (`connected`, `reconnecting`, `demo mode`).
- **Real-time Ember protocol support:**
  - Interactive email + password login (`POST /api/session`) with hidden password input that caches only the returned session token (`0600` permissions) — never your password.
  - Cookie auth (`__Host-session_token` over HTTPS, `session_token` over HTTP) with same-origin `Origin` and `Sec-Fetch-Site: same-origin` headers.
  - REST sidebar and user bootstrap (`GET /api/me`, `GET /api/sidebar`).
  - Room WebSocket (`/api/rooms/<id>/socket?visible=1&protocol=5`) for message history (`welcome` / `resumed` with `since` seq), live updates (`message.created`, `message.updated`, `message.deleted`), and sending messages (`message.create` with `<p>...</p>` plain-text markup).
  - Workspace WebSocket (`/api/socket?visible=1`) for live unread/read badges and room changes, with automatic reconnect backoff.
- **Standalone demo mode (`--demo`)** if no `workspace_url` is configured.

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
go run . --url https://your-ember.example.com   # prompts for email & password
go run . --demo                                 # offline demo with mock data
```

## Configuration

Create `~/.config/ember-tui/config.toml` (on Windows, `%APPDATA%\ember-tui\config.toml` is also checked):

```toml
workspace_url = "https://your-ember.example.com"
```

### Signing in with email & password

Run `ember-tui` (or pass `--url https://your-ember.example.com`). When no session token is saved yet, it prompts for your **email and password** (hidden input), signs in via `POST /api/session`, and saves only the returned session token (never your password) to `config.toml` with `0600` permissions.

To re-authenticate, remove `token` from `config.toml` and run `ember-tui` again. You can also pass an existing `token` via `config.toml`, `EMBER_TOKEN`, or `--token`.

> **Note:** Workspaces configured as **SSO-only** or **Memberful members-only** disable password sign-in for non-administrators; in that case, pass a browser session cookie via `--token` / `EMBER_TOKEN` / `config.toml`.

### Precedence (highest to lowest)

1. CLI flags: `--url`, `--token`, `--config`, `--demo`
2. Environment variables: `EMBER_URL`, `EMBER_TOKEN`, `EMBER_CONFIG`
3. Config file: `~/.config/ember-tui/config.toml`

If `workspace_url` is not set, `ember-tui` falls back to `--demo` mode automatically.

## Controls

| Key | Action |
| --- | --- |
| `Up` / `Down` or `Ctrl+P` / `Ctrl+N` | Switch rooms |
| `Enter` | Send message to active room |
| `PgUp` / `PgDn` (or mouse wheel) | Scroll message history |
| `Esc` or `Ctrl+C` | Quit cleanly |
