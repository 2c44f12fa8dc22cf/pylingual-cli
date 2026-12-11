package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/mattn/go-isatty"

	"github.com/stylings/pylingual-cli/internal/api"
	"github.com/stylings/pylingual-cli/internal/cli"
	"github.com/stylings/pylingual-cli/internal/files"
	"github.com/stylings/pylingual-cli/internal/runner"
	"github.com/stylings/pylingual-cli/internal/ui"
)

func main() {
	cfg, err := cli.Parse(os.Args[1:], os.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		if errors.Is(err, cli.ErrUsage) {
			os.Exit(2)
		}
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	discovery, err := files.Discover(cfg.Inputs, cfg.OutDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	for _, warning := range discovery.Warnings {
		fmt.Fprintf(os.Stderr, "warning: %s\n", warning)
	}
	if len(discovery.Jobs) == 0 {
		fmt.Fprintln(os.Stderr, "error: no .pyc files found")
		os.Exit(1)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	client := api.NewClient(api.Config{
		BaseURL: cfg.BaseURL,
		Timeout: cfg.Timeout,
	})
	run := runner.New(client, runner.Config{
		Concurrency:  cfg.Concurrency,
		PollInterval: cfg.PollInterval,
	})

	events := run.Start(ctx, discovery.Jobs)
	plain := cfg.Plain || os.Getenv("CI") != "" || !isatty.IsTerminal(os.Stdout.Fd())

	var summary runner.Summary
	if plain {
		summary = ui.RunPlain(os.Stdout, discovery.Jobs, events)
	} else {
		summary, err = ui.RunRich(ctx, cancel, discovery.Jobs, events)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ui error: %v\n", err)
			os.Exit(1)
		}
	}

	if ctx.Err() != nil {
		os.Exit(130)
	}
	if summary.Failed > 0 {
		os.Exit(1)
	}
}
