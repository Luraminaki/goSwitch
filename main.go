// Command goSwitch serves the switch puzzle game over HTTP: it loads config.json from
// the working directory, listens on its Port (or $PORT) and shuts down gracefully on
// SIGINT or SIGTERM.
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

// shutdownTimeout bounds how long in-flight requests get to finish after a shutdown
// signal before the server is forced closed. Open /wait streams end at once: every
// request context derives from the signal context.
const shutdownTimeout = 10 * time.Second

// defaultVersion is shown if the embedded VERSION file is empty, so the version badge
// never renders as a bare "v".
const defaultVersion = "dev"

// rawVersion is the repository's VERSION file, the one place the release number is
// written.
//
//go:embed VERSION
var rawVersion string

// version is the release number the app shows, see trimmedVersion.
var version = trimmedVersion()

// trimmedVersion returns rawVersion without its surrounding whitespace (the file ends
// with a newline), or defaultVersion when nothing is left.
func trimmedVersion() string {
	v := strings.TrimSpace(rawVersion)
	if v == "" {
		return defaultVersion
	}
	return v
}

// main runs the app and exits 1 with the reason if it could not start or keep
// serving.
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

	wx, err := webapp.New("./config.json")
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
func shutdown(wx *webapp.App) {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	if err := wx.Server.Shutdown(shutdownCtx); err != nil {
		slog.Error(fmt.Sprintf("error during shutdown: %v", err), logging.FuncAttrKey, logging.Caller())
	}
	if err := wx.LogCloser.Close(); err != nil {
		slog.Error(fmt.Sprintf("failed to close log file: %v", err), logging.FuncAttrKey, logging.Caller())
	}
}
