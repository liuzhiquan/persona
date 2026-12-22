package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/nwverse/persona/sdk/go/ext"
)

const version = "0.1.0"

// Program is the staged package entry point. It has no durable store until the installation record store is ready, so
// the default UI honestly reports that saving is unavailable. Tests and the future manager composition use
// programWithService to exercise a real RecordStore adapter.
func Program() ext.Program { return programWithService(nil) }

func programWithService(service *Service) ext.Program {
	ui := newPage(service)
	return ext.Program{
		ID:       "captures",
		Version:  version,
		Manifest: manifest,
		Init: func(ctx context.Context, _ *ext.Init, _ *ext.Hub) (map[string]any, error) {
			if service != nil {
				go service.Run(ctx)
			}
			return nil, nil
		},
		UI: map[string]ext.Page{
			InboxPage:  {Render: ui.renderInbox, Action: ui.actionInbox},
			ActiveCard: {Render: ui.renderCard},
		},
	}
}

// Run serves the stdio protocol and answers the source manifest command used by packaging checks.
func Run(ctx context.Context, _ string) error {
	if len(os.Args) > 1 && os.Args[1] == "manifest" {
		_, err := os.Stdout.Write(manifest)
		return err
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := ext.Serve(ctx, os.Stdin, os.Stdout, Program())
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}
