package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/NeoLabs-Systems/NeoAgent-OS/installer/internal/config"
	"github.com/NeoLabs-Systems/NeoAgent-OS/installer/internal/iso"
	"github.com/NeoLabs-Systems/NeoAgent-OS/installer/internal/ui"
)

// Version is overridden at build time via -ldflags "-X main.Version=...".
var Version = "dev"

func main() {
	var (
		showVersion = flag.Bool("version", false, "Print version and exit")
		headless    = flag.Bool("headless", false, "Build ISO directly from a JSON config file without opening the GUI")
		configPath  = flag.String("config", "", "Path to JSON BuildConfig file (used with --headless)")
		noBrowser   = flag.Bool("no-browser", false, "Start the local UI server without automatically opening a window")
	)
	flag.Parse()

	if *showVersion {
		fmt.Printf("neoagent-os-installer %s\n", Version)
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *headless {
		cfg := config.Default()
		if *configPath != "" {
			raw, err := os.ReadFile(*configPath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "read config: %v\n", err)
				os.Exit(1)
			}
			if err := json.Unmarshal(raw, &cfg); err != nil {
				fmt.Fprintf(os.Stderr, "parse config: %v\n", err)
				os.Exit(1)
			}
		}
		res, err := iso.Build(ctx, cfg, func(ev iso.ProgressEvent) {
			fmt.Printf("[%3d%%] [%s] %s\n", ev.Percent, ev.Step, ev.Message)
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "build failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("\nISO:          %s\nSSH Login:    ssh %s@%s.local\nSSH Password: %s\nNeoAgent:     %s\n",
			res.ISOPath, res.Username, res.Hostname, res.SSHPassword, res.NeoAgentDeb)
		return
	}

	srv := ui.NewServer(Version)
	if err := srv.Start(ctx, !*noBrowser); err != nil {
		fmt.Fprintf(os.Stderr, "installer UI error: %v\n", err)
		os.Exit(1)
	}
}
