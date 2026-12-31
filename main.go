package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	tea "github.com/charmbracelet/bubbletea"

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

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	me, err := client.GetMe(ctx)
	if err != nil {
		cancel()
		fmt.Fprintf(os.Stderr, "ember-tui: failed to authenticate with %s: %v\n", cfg.WorkspaceURL, err)
		fmt.Fprintln(os.Stderr, "Tip: run with --demo to test the UI offline.")
		os.Exit(1)
	}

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
