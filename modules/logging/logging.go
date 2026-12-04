// Package logging sets up goSwitch's process-wide slog logger: a Python-logging-style
// line format written to stdout and a size-bounded rotating file.
package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"sync"

	"gopkg.in/natefinch/lumberjack.v2"
)

// loggerName identifies this app in every log line, mirroring Python's %(name)s
// (there's only one process-wide logger here, so a fixed name is enough).
const loggerName = "goSwitch"

// callerName names the function that made a log call, from the program counter slog
// records with it (slog captures it only for enabled records, so a disabled call costs
// nothing). runtime.CallersFrames resolves inlined frames, so the name is the real
// caller's, never a log/slog wrapper's.
func callerName(pc uintptr) string {
	if pc == 0 {
		return "?"
	}
	frame, _ := runtime.CallersFrames([]uintptr{pc}).Next()
	return frame.Function
}

// prettyHandler renders slog records as:
//
//	[2006-01-02 15:04:05,000] [pid] [name] [LEVEL]: funcName -- message
//
// matching the Python `logging` format
// "[%(asctime)s] [%(process)s] [%(name)s] [%(levelname)s]: %(funcName)s -- %(message)s".
type prettyHandler struct {
	mu    *sync.Mutex
	w     io.Writer
	name  string
	pid   int
	level slog.Level

	// attrs are bound via WithAttrs (e.g. slog.Default().With(...)); their keys are
	// already group-qualified at bind time. groupPrefix is the dot-joined chain of
	// WithGroup names still open, applied to attrs passed directly to a log call.
	attrs       []slog.Attr
	groupPrefix string
}

// newPrettyHandler returns a handler writing lines tagged name to w, from level up.
func newPrettyHandler(w io.Writer, name string, level slog.Level) *prettyHandler {
	return &prettyHandler{
		mu:    &sync.Mutex{},
		w:     w,
		name:  name,
		pid:   os.Getpid(),
		level: level,
	}
}

// Enabled reports whether h writes records at level.
func (h *prettyHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.level
}

// qualifyKey prefixes key with any still-open WithGroup names, matching slog's group
// convention (e.g. group "req" + key "id" -> "req.id").
func qualifyKey(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

// formatAttr renders a as "key=value".
func formatAttr(a slog.Attr) string {
	return a.Key + "=" + a.Value.String()
}

// Handle writes r as one line: the fixed "funcName -- message" shape, followed by any
// bound (WithAttrs) or call-site attribute as "key=value", so no attribute is silently
// dropped.
func (h *prettyHandler) Handle(_ context.Context, r slog.Record) error {
	parts := make([]string, 0, len(h.attrs)+r.NumAttrs())
	for _, a := range h.attrs {
		parts = append(parts, formatAttr(a))
	}

	r.Attrs(func(a slog.Attr) bool {
		parts = append(parts, formatAttr(slog.Attr{Key: qualifyKey(h.groupPrefix, a.Key), Value: a.Value}))
		return true
	})

	line := fmt.Sprintf("[%s,%03d] [%d] [%s] [%s]: %s -- %s",
		r.Time.Format("2006-01-02 15:04:05"),
		r.Time.Nanosecond()/1e6,
		h.pid,
		h.name,
		r.Level.String(),
		callerName(r.PC),
		r.Message,
	)
	if len(parts) > 0 {
		line += " " + strings.Join(parts, " ")
	}
	line += "\n"

	h.mu.Lock()
	defer h.mu.Unlock()

	_, err := io.WriteString(h.w, line)
	return err
}

// WithAttrs returns a copy of h that adds as, group-qualified now, to every line.
func (h *prettyHandler) WithAttrs(as []slog.Attr) slog.Handler {
	if len(as) == 0 {
		return h
	}

	qualified := make([]slog.Attr, 0, len(as))
	for _, a := range as {
		qualified = append(qualified, slog.Attr{Key: qualifyKey(h.groupPrefix, a.Key), Value: a.Value})
	}

	next := *h
	next.attrs = append(append([]slog.Attr{}, h.attrs...), qualified...)
	return &next
}

// WithGroup returns a copy of h that qualifies later call-site attribute keys with name.
func (h *prettyHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}

	next := *h
	next.groupPrefix = qualifyKey(h.groupPrefix, name)
	return &next
}

// ParseLevel maps a level name (case-insensitive) to a slog.Level.
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToUpper(s) {
	case "DEBUG":
		return slog.LevelDebug, nil
	case "INFO":
		return slog.LevelInfo, nil
	case "WARN", "WARNING":
		return slog.LevelWarn, nil
	case "ERROR":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("unknown log level %q (want DEBUG, INFO, WARN, or ERROR)", s)
	}
}

// Options configures Setup's rotating log file and minimum level.
type Options struct {
	// FilePath is where the log file is written; rotated files sit next to it.
	FilePath string
	// MaxSizeMB is the size in megabytes at which the file is rotated.
	MaxSizeMB int
	// MaxBackups is how many rotated files are kept.
	MaxBackups int
	// Level is the minimum level logged.
	Level slog.Level
}

// Setup directs slog's default logger to both stdout and a size/count-bounded rotating
// file, so logs stay visible in the console while also persisting to disk. The
// returned io.Closer releases the log file's handle.
//
// Setup replaces the process-wide default logger, so production calls it once (at
// startup). A caller that calls it again, e.g. a test building several apps, must
// Close the previous io.Closer first, or that rotator's open file handle leaks.
func Setup(opts Options) io.Closer {
	rotator := &lumberjack.Logger{
		Filename:   opts.FilePath,
		MaxSize:    opts.MaxSizeMB,
		MaxBackups: opts.MaxBackups,
	}

	out := io.MultiWriter(os.Stdout, rotator)
	slog.SetDefault(slog.New(newPrettyHandler(out, loggerName, opts.Level)))

	return rotator
}
