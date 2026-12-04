package logging

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// testLoggerName is the logger name test handlers print, distinct from loggerName.
const testLoggerName = "testapp"

// restoreDefaultLogger puts slog's current default logger back when the test ends.
func restoreDefaultLogger(t *testing.T) {
	t.Helper()

	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })
}

// useDefaultHandler installs h as slog's default handler for the rest of the test.
func useDefaultHandler(t *testing.T, h slog.Handler) {
	t.Helper()

	restoreDefaultLogger(t)
	slog.SetDefault(slog.New(h))
}

// TestParseLevel checks every accepted level name, in any case, and the rejected ones.
func TestParseLevel(t *testing.T) {
	tests := []struct {
		in      string
		want    slog.Level
		wantErr bool
	}{
		{"DEBUG", slog.LevelDebug, false},
		{"debug", slog.LevelDebug, false},
		{"INFO", slog.LevelInfo, false},
		{"WARN", slog.LevelWarn, false},
		{"WARNING", slog.LevelWarn, false},
		{"ERROR", slog.LevelError, false},
		{"VERBOSE", 0, true},
		{"", 0, true},
	}

	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseLevel(tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ParseLevel(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			}
			if err == nil && got != tt.want {
				t.Errorf("ParseLevel(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

// TestPrettyHandlerFormat regression-checks the line shape the user asked for:
// "[%(asctime)s] [%(process)s] [%(name)s] [%(levelname)s]: %(funcName)s -- %(message)s".
//
// funcName comes from the program counter slog records with each call.
func TestPrettyHandlerFormat(t *testing.T) {
	var buf bytes.Buffer
	useDefaultHandler(t, newPrettyHandler(&buf, testLoggerName, slog.LevelDebug))

	slog.Info("hello world")

	out := buf.String()

	pattern := `^\[\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2},\d{3}\] \[\d+\] \[` + testLoggerName + `\] \[INFO\]: (\S+) -- hello world\n$`
	re := regexp.MustCompile(pattern)
	match := re.FindStringSubmatch(out)
	if match == nil {
		t.Fatalf("log line %q does not match expected format %q", out, pattern)
	}

	if !strings.Contains(match[1], "TestPrettyHandlerFormat") {
		t.Errorf("funcName = %q, expected it to identify the calling test function", match[1])
	}

	if !strings.Contains(out, "["+strconv.Itoa(os.Getpid())+"]") {
		t.Errorf("log line %q does not contain the process's own PID", out)
	}
}

// logFromHelper logs through the default logger from a small, inlinable function: the
// line must name it, not a log/slog frame it was inlined into.
func logFromHelper() {
	slog.Warn("from a helper")
}

// TestPrettyHandlerNamesTheRealCaller is a regression test for the function-name
// lookup: each call shape (package-level slog, a Logger's method, a closure, an
// inlinable helper) must name the function that logged.
func TestPrettyHandlerNamesTheRealCaller(t *testing.T) {
	var buf bytes.Buffer
	h := newPrettyHandler(&buf, testLoggerName, slog.LevelDebug)
	useDefaultHandler(t, h)

	slog.New(h).Debug("from a logger")
	func() { slog.Info("from a closure") }()
	logFromHelper()

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	want := []string{
		"logging.TestPrettyHandlerNamesTheRealCaller -- from a logger",
		"logging.TestPrettyHandlerNamesTheRealCaller.func1 -- from a closure",
		"logging.logFromHelper -- from a helper",
	}
	if len(lines) != len(want) {
		t.Fatalf("logged %d lines, want %d: %q", len(lines), len(want), lines)
	}
	for i, line := range lines {
		if !strings.HasSuffix(line, want[i]) {
			t.Errorf("line %d = %q, want it to end with %q", i, line, want[i])
		}
	}
}

// TestPrettyHandlerRespectsLevel checks records below the handler's level are dropped.
func TestPrettyHandlerRespectsLevel(t *testing.T) {
	var buf bytes.Buffer
	useDefaultHandler(t, newPrettyHandler(&buf, testLoggerName, slog.LevelWarn))

	slog.Debug("debug message")
	slog.Info("info message")
	slog.Warn("warn message")
	slog.Error("error message")

	out := buf.String()

	if strings.Contains(out, "debug message") || strings.Contains(out, "info message") {
		t.Errorf("handler with level=WARN should suppress DEBUG/INFO, got: %s", out)
	}
	if !strings.Contains(out, "warn message") || !strings.Contains(out, "error message") {
		t.Errorf("handler with level=WARN should pass through WARN/ERROR, got: %s", out)
	}
}

// TestPrettyHandlerWithAttrsBindsAttrs is a regression test: WithAttrs used to be a
// silent no-op, so a future slog.Default().With(...) call would drop its attrs on the
// floor instead of surfacing them in the log line.
func TestPrettyHandlerWithAttrsBindsAttrs(t *testing.T) {
	var buf bytes.Buffer
	h := newPrettyHandler(&buf, testLoggerName, slog.LevelDebug)

	bound := h.WithAttrs([]slog.Attr{slog.String("k", "v")})
	if bound == h {
		t.Fatal("WithAttrs() with a non-empty slice should return a distinct handler")
	}

	logger := slog.New(bound)
	logger.Info("hello")

	out := buf.String()
	if !strings.Contains(out, "k=v") {
		t.Errorf("log line %q does not contain the bound attr k=v", out)
	}

	// The original handler must be untouched (WithAttrs returns a modified copy).
	buf.Reset()
	slog.New(h).Info("hello")
	if strings.Contains(buf.String(), "k=v") {
		t.Errorf("original handler should not have picked up the bound attr, got: %s", buf.String())
	}
}

// TestPrettyHandlerWithGroupQualifiesKeys is a regression test for the same silent-drop
// class of bug as TestPrettyHandlerWithAttrsBindsAttrs, but for WithGroup: attrs passed
// at the call site under an open group must come out group-qualified (group.key), not
// vanish or appear unqualified.
func TestPrettyHandlerWithGroupQualifiesKeys(t *testing.T) {
	var buf bytes.Buffer
	h := newPrettyHandler(&buf, testLoggerName, slog.LevelDebug)

	grouped := h.WithGroup("req")
	if grouped == h {
		t.Fatal("WithGroup() with a non-empty name should return a distinct handler")
	}

	slog.New(grouped).Info("hello", "id", "42")

	out := buf.String()
	if !strings.Contains(out, "req.id=42") {
		t.Errorf("log line %q does not contain the group-qualified attr req.id=42", out)
	}
}

// TestPrettyHandlerWithEmptyAttrsOrGroupAreNoOps checks nothing to bind returns the same
// handler.
func TestPrettyHandlerWithEmptyAttrsOrGroupAreNoOps(t *testing.T) {
	var buf bytes.Buffer
	h := newPrettyHandler(&buf, testLoggerName, slog.LevelDebug)

	if h.WithAttrs(nil) != h {
		t.Error("WithAttrs(nil) should return the same handler (nothing to bind)")
	}
	if h.WithGroup("") != h {
		t.Error(`WithGroup("") should return the same handler (no group to open)`)
	}
	if !h.Enabled(context.Background(), slog.LevelDebug) {
		t.Error("Enabled() should return true for a level at or above the handler's threshold")
	}
}

// TestSetupWritesToConfiguredFile checks Setup creates the configured file, honors the
// level, and returns an io.Closer that actually releases the file handle.
func TestSetupWritesToConfiguredFile(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "test.log")

	restoreDefaultLogger(t)
	closer := Setup(Options{FilePath: logPath, MaxSizeMB: 5, MaxBackups: 3, Level: slog.LevelWarn})

	slog.Info("this should be suppressed by level WARN")
	slog.Warn("this should reach the file")

	if err := closer.Close(); err != nil {
		t.Fatalf("Close() on the returned io.Closer failed: %v", err)
	}

	data, err := os.ReadFile(logPath) //nolint:gosec // logPath is built from t.TempDir() in this test, not attacker-controlled
	if err != nil {
		t.Fatalf("Setup did not create the configured log file: %v", err)
	}

	content := string(data)
	if strings.Contains(content, "this should be suppressed") {
		t.Errorf("log file contains a DEBUG/INFO line despite level WARN, got: %s", content)
	}
	if !strings.Contains(content, "this should reach the file") {
		t.Errorf("log file is missing the expected WARN line, got: %s", content)
	}
	if !strings.Contains(content, "["+loggerName+"]") {
		t.Errorf("log file lines should carry the app's logger name, got: %s", content)
	}
}
