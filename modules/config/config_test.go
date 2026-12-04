package config

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	grid "goSwitch/modules/grid"
)

// TestDefaultNeighborhood checks the default neighborhood keeps the enabled patterns.
func TestDefaultNeighborhood(t *testing.T) {
	config := &Config{
		ToggleSequence:          []bool{true, false, true},
		AvailableToggleSequence: grid.SupportedPatterns,
	}

	if got, want := config.DefaultNeighborhood(), []int{0, 8}; !slices.Equal(got, want) {
		t.Errorf("DefaultNeighborhood() = %v, want %v", got, want)
	}
}

// TestDefaultNeighborhoodShorterToggleSequence pins the result when ToggleSequence is
// shorter than AvailableToggleSequence, which only a hand-built (unvalidated) Config can
// be: the missing entries count as off instead of panicking.
func TestDefaultNeighborhoodShorterToggleSequence(t *testing.T) {
	config := &Config{
		ToggleSequence:          []bool{true},
		AvailableToggleSequence: grid.SupportedPatterns,
	}

	if got, want := config.DefaultNeighborhood(), []int{0}; !slices.Equal(got, want) {
		t.Errorf("DefaultNeighborhood() = %v, want %v", got, want)
	}
}

// validConfig returns a configuration validateConfig accepts, for tests to break one
// field at a time.
func validConfig() Config {
	return Config{
		Port:                            "10000",
		Dim:                             3,
		ToggleSequence:                  []bool{true, true, false},
		AvailableToggleSequence:         grid.SupportedPatterns,
		MaxSessions:                     10,
		SessionTTLSeconds:               1800,
		SessionIdleTimeoutSeconds:       300,
		SessionWaitCheckIntervalSeconds: 2,
		MaxWaitingConnections:           50,
		LogFilePath:                     "./logs/goswitch.log",
		LogMaxSizeMB:                    5,
		LogMaxBackups:                   5,
		LogLevel:                        "INFO",
		RateLimitRequestsPerSecond:      5,
		RateLimitBurst:                  10,
	}
}

// TestValidateConfigAccepts checks valid values, boundaries included, pass validation.
func TestValidateConfigAccepts(t *testing.T) {
	tests := []struct {
		name   string
		modify func(*Config)
	}{
		{"the fixture as is", func(*Config) {}},
		{"port 0 (OS-picked)", func(c *Config) { c.Port = "0" }},
		{"port 65535", func(c *Config) { c.Port = "65535" }},
		{"dim 2", func(c *Config) { c.Dim = 2 }},
		{"dim 5", func(c *Config) { c.Dim = 5 }},
		{"idle timeout equal to ttl", func(c *Config) { c.SessionIdleTimeoutSeconds = c.SessionTTLSeconds }},
		{"log level WARNING", func(c *Config) { c.LogLevel = "WARNING" }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validConfig()
			tt.modify(&c)
			if err := validateConfig(&c); err != nil {
				t.Errorf("validateConfig() with %s = %v, want nil", tt.name, err)
			}
		})
	}
}

// TestValidateConfigRejects checks every invalid value is rejected for the right
// reason: the error must name the field at fault, not a later check it trips.
func TestValidateConfigRejects(t *testing.T) {
	tests := []struct {
		name   string
		modify func(*Config)
		field  string
	}{
		{"empty port", func(c *Config) { c.Port = "" }, "Port"},
		{"non-numeric port", func(c *Config) { c.Port = "abc" }, "Port"},
		{"negative port", func(c *Config) { c.Port = "-1" }, "Port"},
		{"port 65536", func(c *Config) { c.Port = "65536" }, "Port"},
		{"dim 1", func(c *Config) { c.Dim = 1 }, "Dim"},
		{"dim 6", func(c *Config) { c.Dim = 6 }, "Dim"},
		{"mismatched toggle sequence length", func(c *Config) { c.ToggleSequence = []bool{true} }, "ToggleSequence"},
		{"no pattern enabled", func(c *Config) { c.ToggleSequence = []bool{false, false, false} }, "ToggleSequence"},
		{"empty available toggle sequence", func(c *Config) { c.AvailableToggleSequence = []int{} }, "AvailableToggleSequence"},
		{"unsupported pattern", func(c *Config) { c.AvailableToggleSequence = []int{0, 4, 99} }, "AvailableToggleSequence"},
		{"duplicate pattern", func(c *Config) { c.AvailableToggleSequence = []int{0, 0, 4} }, "AvailableToggleSequence"},
		{"no puzzle at the default size", func(c *Config) { c.Dim = 2; c.ToggleSequence = []bool{true, true, true} }, "Dim"},
		{"zero max sessions", func(c *Config) { c.MaxSessions = 0 }, "MaxSessions"},
		{"zero ttl", func(c *Config) { c.SessionTTLSeconds = 0 }, "SessionTTLSeconds"},
		{"zero idle timeout", func(c *Config) { c.SessionIdleTimeoutSeconds = 0 }, "SessionIdleTimeoutSeconds"},
		{"idle timeout over ttl", func(c *Config) { c.SessionIdleTimeoutSeconds = c.SessionTTLSeconds + 1 }, "SessionIdleTimeoutSeconds"},
		{"zero wait check interval", func(c *Config) { c.SessionWaitCheckIntervalSeconds = 0 }, "SessionWaitCheckIntervalSeconds"},
		{"zero max waiting connections", func(c *Config) { c.MaxWaitingConnections = 0 }, "MaxWaitingConnections"},
		{"empty log file path", func(c *Config) { c.LogFilePath = "" }, "LogFilePath"},
		{"zero log max size", func(c *Config) { c.LogMaxSizeMB = 0 }, "LogMaxSizeMB"},
		{"zero log max backups", func(c *Config) { c.LogMaxBackups = 0 }, "LogMaxBackups"},
		{"unknown log level", func(c *Config) { c.LogLevel = "VERBOSE" }, "LogLevel"},
		{"zero rate limit", func(c *Config) { c.RateLimitRequestsPerSecond = 0 }, "RateLimitRequestsPerSecond"},
		{"zero rate limit burst", func(c *Config) { c.RateLimitBurst = 0 }, "RateLimitBurst"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validConfig()
			tt.modify(&c)
			err := validateConfig(&c)
			if err == nil || !strings.Contains(err.Error(), "'"+tt.field+"'") {
				t.Errorf("validateConfig() with %s = %v, want an error naming '%s'", tt.name, err, tt.field)
			}
		})
	}
}

// writeConfigFile writes data as a config.json in a temp dir and returns its path.
func writeConfigFile(t *testing.T, data []byte) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("failed to write temp config: %v", err)
	}
	return path
}

// marshalConfig encodes config as JSON, failing the test on error.
func marshalConfig(t *testing.T, config Config) []byte {
	t.Helper()

	data, err := json.Marshal(config)
	if err != nil {
		t.Fatalf("failed to marshal the config: %v", err)
	}
	return data
}

// unsetEnv removes key from the environment for the rest of the test, restoring it after.
func unsetEnv(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "") // registers the restore
	if err := os.Unsetenv(key); err != nil {
		t.Fatalf("unsetting %s: %v", key, err)
	}
}

// TestLoadValidFile checks a valid file loads as written when no override is set.
func TestLoadValidFile(t *testing.T) {
	unsetEnv(t, portEnvVar)
	config, err := Load(writeConfigFile(t, marshalConfig(t, validConfig())))
	if err != nil {
		t.Fatalf("Load() on a valid file = %v, want nil", err)
	}
	if config.Port != "10000" || config.Dim != 3 || config.MaxSessions != 10 || config.Level != slog.LevelInfo {
		t.Errorf("Load() = %+v, unexpected values", config)
	}
}

// TestLoadReportsUnreadableFiles checks a missing or malformed file is an error naming
// the file.
func TestLoadReportsUnreadableFiles(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent.json")
	if _, err := Load(missing); err == nil || !strings.Contains(err.Error(), "opening "+missing) {
		t.Errorf("Load() on a missing file = %v, want an error opening it", err)
	}

	malformed := writeConfigFile(t, []byte("{"))
	if _, err := Load(malformed); err == nil || !strings.Contains(err.Error(), "parsing "+malformed) {
		t.Errorf("Load() on malformed JSON = %v, want an error parsing it", err)
	}
}

// TestLoadRejectsUnknownKey is a regression test: a misspelled key used to be
// ignored, silently leaving its field at the zero value or its default.
func TestLoadRejectsUnknownKey(t *testing.T) {
	data := marshalConfig(t, validConfig())
	data = bytes.Replace(data, []byte(`"MaxSessions"`), []byte(`"MaxSession"`), 1)

	_, err := Load(writeConfigFile(t, data))
	if err == nil || !strings.Contains(err.Error(), `unknown field "MaxSession"`) {
		t.Fatalf("Load() with a misspelled key = %v, want an unknown-field error", err)
	}
}

// TestLoadTrustProxyHeadersOverride checks GOSWITCH_TRUST_PROXY_HEADERS replaces the file's
// value and is validated.
func TestLoadTrustProxyHeadersOverride(t *testing.T) {
	path := writeConfigFile(t, marshalConfig(t, validConfig()))

	t.Setenv(trustProxyHeadersEnvVar, "true")
	config, err := Load(path)
	if err != nil || !config.TrustProxyHeaders {
		t.Fatalf("Load() with %s=true = (TrustProxyHeaders=%v, %v), want (true, nil)", trustProxyHeadersEnvVar, config.TrustProxyHeaders, err)
	}

	t.Setenv(trustProxyHeadersEnvVar, "maybe")
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), trustProxyHeadersEnvVar) {
		t.Fatalf("Load() with %s=maybe = %v, want an error naming the variable", trustProxyHeadersEnvVar, err)
	}
}

// TestLoadLogLevelOverride checks GOSWITCH_LOG_LEVEL replaces the file's value and is
// validated.
func TestLoadLogLevelOverride(t *testing.T) {
	path := writeConfigFile(t, marshalConfig(t, validConfig()))

	t.Setenv(logLevelEnvVar, "debug")
	config, err := Load(path)
	if err != nil || config.LogLevel != "debug" || config.Level != slog.LevelDebug {
		t.Fatalf("Load() with %s=debug = (LogLevel=%q, Level=%v, %v), want (\"debug\", DEBUG, nil)",
			logLevelEnvVar, config.LogLevel, config.Level, err)
	}

	t.Setenv(logLevelEnvVar, "VERBOSE")
	_, err = Load(path)
	if err == nil || !strings.Contains(err.Error(), logLevelEnvVar) || strings.Contains(err.Error(), "'LogLevel'") {
		t.Fatalf("Load() with %s=VERBOSE = %v, want an error naming the variable, not the file's key", logLevelEnvVar, err)
	}
}

// TestLoadPortOverride checks PORT replaces Port and is validated like Port.
func TestLoadPortOverride(t *testing.T) {
	path := writeConfigFile(t, marshalConfig(t, validConfig()))

	t.Setenv(portEnvVar, "12345")
	config, err := Load(path)
	if err != nil || config.Port != "12345" {
		t.Fatalf("Load() with %s=12345 = (Port=%q, %v), want (\"12345\", nil)", portEnvVar, config.Port, err)
	}

	for _, bad := range []string{"http", "65536"} {
		t.Setenv(portEnvVar, bad)
		if _, err := Load(path); err == nil || !strings.Contains(err.Error(), portEnvVar+" must") {
			t.Errorf("Load() with %s=%q = %v, want an error naming the variable", portEnvVar, bad, err)
		}
	}
}

// TestLoadEmptyPortIsUnset is a regression test: an empty PORT (a shell's "PORT=") was
// refused at startup as an empty port, where it means the variable is unset.
func TestLoadEmptyPortIsUnset(t *testing.T) {
	t.Setenv(portEnvVar, "")

	config, err := Load(writeConfigFile(t, marshalConfig(t, validConfig())))
	if err != nil || config.Port != "10000" {
		t.Fatalf("Load() with %s=\"\" = (Port=%q, %v), want (\"10000\", nil): the file's Port", portEnvVar, config.Port, err)
	}
}

// TestRealConfigJSONIsValid guards the committed config.json: no other test loads it.
func TestRealConfigJSONIsValid(t *testing.T) {
	if _, err := Load(filepath.Join("..", "..", "config.json")); err != nil {
		t.Fatalf("repo-root config.json no longer loads: %v", err)
	}
}
