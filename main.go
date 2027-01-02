package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"

	"ember-tui/internal/api"
	"ember-tui/internal/config"
	"ember-tui/internal/ui"
)

func main() {
	urlFlag := flag.String("url", "", "Ember workspace URL (overrides config and EMBER_URL)")
	tokenFlag := flag.String("token", "", "Ember session token (overrides config and EMBER_TOKEN)")
	configFlag := flag.String("config", "", "Path to config.toml (default ~/.config/ember-tui/config.toml)")
	demoFlag := flag.Bool("demo", false, "Run with mock rooms and messages without connecting to a server")
	flag.Parse()

	cfg, err := config.Load(config.Overrides{
		WorkspaceURL: *urlFlag,
		Token:        *tokenFlag,
		ConfigPath:   *configFlag,
		Demo:         *demoFlag,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "ember-tui: %v\n", err)
		os.Exit(1)
	}

	client := api.NewClient(cfg)
	defer client.Close()

	var me api.Me
	if !cfg.Demo && cfg.Token == "" {
		email, password, err := promptCredentials(cfg.WorkspaceURL)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ember-tui: %v\n", err)
			os.Exit(1)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		var token string
		me, token, err = client.Login(ctx, email, password)
		cancel()
		if err != nil {
			fmt.Fprintf(os.Stderr, "ember-tui: sign-in failed: %v\n", err)
			os.Exit(1)
		}
		if err := config.SaveToken(cfg.ConfigPath, cfg.WorkspaceURL, token); err != nil {
			fmt.Fprintf(os.Stderr, "ember-tui: warning: could not save session token: %v\n", err)
		} else {
			fmt.Fprintf(os.Stderr, "Signed in as %s. Session token saved to %s.\n", me.Name, cfg.ConfigPath)
		}
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		me, err = client.GetMe(ctx)
		cancel()
		if err != nil {
			fmt.Fprintf(os.Stderr, "ember-tui: failed to authenticate with %s: %v\n", cfg.WorkspaceURL, err)
			fmt.Fprintln(os.Stderr, "Tip: remove the saved token to sign in again, or run with --demo.")
			os.Exit(1)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	rooms, err := client.ListRooms(ctx)
	cancel()
	if err != nil {
		fmt.Fprintf(os.Stderr, "ember-tui: failed to load rooms: %v\n", err)
		os.Exit(1)
	}

	p := tea.NewProgram(
		ui.New(client, me, rooms),
		tea.WithAltScreen(),
		tea.WithMouseCellMotion(),
	)
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "ember-tui: %v\n", err)
		os.Exit(1)
	}
}

func promptCredentials(workspaceURL string) (email, password string, err error) {
	reader := bufio.NewReader(os.Stdin)
	fmt.Fprintf(os.Stderr, "Sign in to %s\n", workspaceURL)
	fmt.Fprint(os.Stderr, "Email: ")
	email, err = reader.ReadString('\n')
	if err != nil {
		return "", "", fmt.Errorf("read email: %w", err)
	}
	email = strings.TrimSpace(email)
	if email == "" {
		return "", "", fmt.Errorf("email is required")
	}

	fmt.Fprint(os.Stderr, "Password: ")
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		pwBytes, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", "", fmt.Errorf("read password: %w", err)
		}
		password = string(pwBytes)
	} else {
		pw, err := reader.ReadString('\n')
		if err != nil {
			return "", "", fmt.Errorf("read password: %w", err)
		}
		password = strings.TrimRight(pw, "\r\n")
	}
	if password == "" {
		return "", "", fmt.Errorf("password is required")
	}
	return email, password, nil
}
