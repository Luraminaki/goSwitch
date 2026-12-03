package utils

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	grid "goSwitch/modules/grid"
)

func TestBuildNeighborhoodFromConfig(t *testing.T) {
	config := &Config{
		ToggleSequence:          []bool{true, false, true},
		AvailableToggleSequence: grid.SupportedPatterns,
	}

	got := BuildNeighborhoodFromConfig(config)
	want := []int{0, 8}
	if !slices.Equal(got, want) {
		t.Errorf("BuildNeighborhoodFromConfig() = %v, want %v", got, want)
	}
}

// TestBuildNeighborhoodFromConfigShorterToggleSequence documents BuildNeighborhoodFromConfig's
// behavior when ToggleSequence is shorter than AvailableToggleSequence -- only reachable
// if a caller bypasses ParseJSONConfig/validateConfig (which guarantee equal lengths for
// any Config that passes validation). It now stops at the shorter length instead of
// panicking with an index-out-of-range.
func TestBuildNeighborhoodFromConfigShorterToggleSequence(t *testing.T) {
	config := &Config{
		ToggleSequence:          []bool{true}, // shorter than AvailableToggleSequence
		AvailableToggleSequence: grid.SupportedPatterns,
	}

	got := BuildNeighborhoodFromConfig(config)
	want := []int{0}
	if !slices.Equal(got, want) {
		t.Errorf("BuildNeighborhoodFromConfig() = %v, want %v", got, want)
	}
}

func TestBuildToggleSequenceFromRequest(t *testing.T) {
	got := BuildToggleSequenceFromRequest([]int{grid.PatternSelf, grid.PatternDiagonal}, grid.SupportedPatterns)
	want := []bool{true, false, true}

	if len(got) != len(want) {
		t.Fatalf("BuildToggleSequenceFromRequest() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("BuildToggleSequenceFromRequest() = %v, want %v", got, want)
		}
	}
}

// TestBuildToggleSequenceFromRequestSilentlyDropsUnknownValues documents
// BuildToggleSequenceFromRequest's behavior for a neighborhood value that isn't present
// in availableToggleSequence at all: it's simply absent from the result with no error,
// since this function has no validation of its own (in production, ParseNeighborhood
// already rejects such values before this is ever called).
func TestBuildToggleSequenceFromRequestSilentlyDropsUnknownValues(t *testing.T) {
	got := BuildToggleSequenceFromRequest([]int{grid.PatternSelf, 99}, grid.SupportedPatterns)
	want := []bool{true, false, false}

	if len(got) != len(want) {
		t.Fatalf("BuildToggleSequenceFromRequest() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("BuildToggleSequenceFromRequest() = %v, want %v", got, want)
		}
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

func TestParseJSONConfigValidFile(t *testing.T) {
	config := ParseJSONConfig(writeConfigFile(t, marshalConfig(t, validConfig())))

	if config.Port != "10000" || config.Dim != 3 || config.MaxSessions != 10 {
		t.Errorf("ParseJSONConfig() = %+v, unexpected values", config)
	}
}

// TestLoadConfigRejectsUnknownKey is a regression test: a misspelled key used to be
// ignored, silently leaving its field at the zero value or its default.
func TestLoadConfigRejectsUnknownKey(t *testing.T) {
	data := marshalConfig(t, validConfig())
	data = bytes.Replace(data, []byte(`"MaxSessions"`), []byte(`"MaxSession"`), 1)

	_, err := loadConfig(writeConfigFile(t, data))
	if err == nil || !strings.Contains(err.Error(), `unknown field "MaxSession"`) {
		t.Fatalf("loadConfig() with a misspelled key = %v, want an unknown-field error", err)
	}
}

func TestLoadConfigTrustProxyHeadersOverride(t *testing.T) {
	path := writeConfigFile(t, marshalConfig(t, validConfig()))

	t.Setenv(trustProxyHeadersEnvVar, "true")
	config, err := loadConfig(path)
	if err != nil || !config.TrustProxyHeaders {
		t.Fatalf("loadConfig() with %s=true = (TrustProxyHeaders=%v, %v), want (true, nil)", trustProxyHeadersEnvVar, config.TrustProxyHeaders, err)
	}

	t.Setenv(trustProxyHeadersEnvVar, "maybe")
	if _, err := loadConfig(path); err == nil || !strings.Contains(err.Error(), trustProxyHeadersEnvVar) {
		t.Fatalf("loadConfig() with %s=maybe = %v, want an error naming the variable", trustProxyHeadersEnvVar, err)
	}
}

func TestLoadConfigLogLevelOverride(t *testing.T) {
	path := writeConfigFile(t, marshalConfig(t, validConfig()))

	t.Setenv(logLevelEnvVar, "debug")
	config, err := loadConfig(path)
	if err != nil || config.LogLevel != "debug" {
		t.Fatalf("loadConfig() with %s=debug = (LogLevel=%q, %v), want (\"debug\", nil)", logLevelEnvVar, config.LogLevel, err)
	}

	t.Setenv(logLevelEnvVar, "VERBOSE")
	if _, err := loadConfig(path); err == nil || !strings.Contains(err.Error(), logLevelEnvVar) {
		t.Fatalf("loadConfig() with %s=VERBOSE = %v, want an error naming the variable", logLevelEnvVar, err)
	}
}

// TestRealConfigJSONIsValid guards the committed config.json: no other test loads it.
func TestRealConfigJSONIsValid(t *testing.T) {
	if _, err := loadConfig(filepath.Join("..", "..", "config.json")); err != nil {
		t.Fatalf("repo-root config.json no longer loads: %v", err)
	}
}
