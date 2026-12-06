// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Command sshtash-mail is the mail plugin's daemon: it takes the mail sent
// to sshtash's repositories, issues and patches, and answers sshtash of
// them. See internal/plugin/mail/sshtash-mail.example.toml.
//
//	sshtash-mail --config /etc/sshtash/mail.toml
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/onee-only/sshtash/internal/plugin/mail/internal/daemon"
)

func main() {
	config := flag.String("config", "sshtash-mail.toml", "the configuration file")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(*config, log); err != nil {
		fmt.Fprintln(os.Stderr, "sshtash-mail:", err)
		os.Exit(1)
	}
}

func run(config string, log *slog.Logger) error {
	conf, err := daemon.Load(config)
	if err != nil {
		return err
	}
	d, err := daemon.New(conf, log)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return d.Run(ctx)
}
