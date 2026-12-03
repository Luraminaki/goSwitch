package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	logging "goSwitch/modules/logging"
	webapp "goSwitch/modules/webapp"
)

// shutdownTimeout bounds how long in-flight requests get to finish once a shutdown
// signal arrives, before the server is forced closed. Open /wait streams don't count
// against it: every request context derives from the signal context, so they end as
// soon as the signal arrives.
const shutdownTimeout = 10 * time.Second

// defaultVersion is shown if the embedded VERSION file is ever empty, so the frontend
// badge never silently renders as a bare "v".
const defaultVersion = "dev"

//go:embed VERSION
var rawVersion string

// version is embedded from the repo-root VERSION file -- the single source of truth
// bumped by hand at release time; the CHANGELOG and the in-app badge both trace back
// to it instead of each carrying their own copy of the number. Trimmed once here
// (embedded files commonly end in a trailing newline) so nothing downstream has to
// repeat that or risk reading the untrimmed rawVersion directly.
var version = trimmedVersion()

func trimmedVersion() string {
	v := strings.TrimSpace(rawVersion)
	if v == "" {
		return defaultVersion
	}
	return v
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "goSwitch: %v\n", err)
		os.Exit(1)
	}
}

// run builds the app, serves until a shutdown signal arrives or the server fails, then
// shuts it down gracefully. It returns why the app could not start or keep serving.
func run() error {
	// Registered before the server starts, so a signal arriving during startup still
	// triggers the graceful path instead of killing the process outright.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	wx, err := webapp.NewWebApp("./config.json")
	if err != nil {
		return err
	}
	wx.Version = version
	wx.RegisterRoutes()
	wx.Server.Server.BaseContext = func(net.Listener) context.Context { return ctx }

	// Buffered so the goroutine can always send, whether run is still waiting on it
	// (a Start failure) or has already moved on to a signal-triggered shutdown.
	serveErr := make(chan error, 1)
	go func() {
		err := wx.Server.Start(":" + wx.Config.Port)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serveErr <- err
	}()

	select {
	case <-ctx.Done():
		slog.Info("Shutting down...", logging.FuncAttrKey, logging.Caller())
	case err = <-serveErr:
		if err != nil {
			// Logged here too, so the failure reaches the log file operators watch.
			slog.Error(fmt.Sprintf("server failed to start: %v", err), logging.FuncAttrKey, logging.Caller())
			err = fmt.Errorf("server failed to start: %w", err)
		}
	}

	shutdown(wx)
	return err
}

// shutdown stops the server, giving in-flight requests shutdownTimeout to finish, and
// closes the log file.
func shutdown(wx *webapp.WebAppX) {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	if err := wx.Server.Shutdown(shutdownCtx); err != nil {
		slog.Error(fmt.Sprintf("error during shutdown: %v", err), logging.FuncAttrKey, logging.Caller())
	}
	if err := wx.LogCloser.Close(); err != nil {
		slog.Error(fmt.Sprintf("failed to close log file: %v", err), logging.FuncAttrKey, logging.Caller())
	}
}
