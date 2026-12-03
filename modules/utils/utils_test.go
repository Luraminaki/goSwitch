package utils

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
)

func freshResp() map[string]interface{} {
	return map[string]interface{}{"Status": "SUCCESS", "Error": ""}
}

func TestParseDim(t *testing.T) {
	tests := []struct {
		name    string
		jsonMap map[string]interface{}
		wantErr bool
		want    int
	}{
		{"valid", map[string]interface{}{"dim": []string{"3"}}, false, 3},
		{"missing key", map[string]interface{}{}, true, -1},
		{"not a string slice", map[string]interface{}{"dim": 3}, true, -1},
		{"not a number", map[string]interface{}{"dim": []string{"abc"}}, true, -1},
		{"below range", map[string]interface{}{"dim": []string{"1"}}, true, -1},
		{"above range", map[string]interface{}{"dim": []string{"6"}}, true, -1},
		{"overflow (strconv.ErrRange)", map[string]interface{}{"dim": []string{"99999999999999999999"}}, true, -1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, resp := ParseDim(tt.jsonMap, freshResp())
			if got != tt.want {
				t.Errorf("ParseDim() = %d, want %d", got, tt.want)
			}
			isErr := resp["Status"] == "ERROR"
			if isErr != tt.wantErr {
				t.Errorf("ParseDim() error status = %v, want error = %v (resp=%v)", isErr, tt.wantErr, resp)
			}
		})
	}
}

func TestParseNeighborhood(t *testing.T) {
	available := []int{0, 4, 8}

	tests := []struct {
		name    string
		jsonMap map[string]interface{}
		wantErr bool
		want    []int
	}{
		{"valid single", map[string]interface{}{"neighborhood": []string{"4"}}, false, []int{4}},
		{"valid multiple", map[string]interface{}{"neighborhood": []string{"0", "8"}}, false, []int{0, 8}},
		{"missing key", map[string]interface{}{}, true, []int{}},
		{"nil value", map[string]interface{}{"neighborhood": nil}, true, []int{}},
		{"not a number", map[string]interface{}{"neighborhood": []string{"x"}}, true, []int{}},
		{"empty slice", map[string]interface{}{"neighborhood": []string{}}, true, []int{}},
		{"unsupported value", map[string]interface{}{"neighborhood": []string{"99"}}, true, []int{}},
		{"duplicate value", map[string]interface{}{"neighborhood": []string{"4", "4"}}, true, []int{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, resp := ParseNeighborhood(tt.jsonMap, freshResp(), available)
			if !slices.Equal(got, tt.want) {
				t.Errorf("ParseNeighborhood() = %v, want %v", got, tt.want)
			}
			isErr := resp["Status"] == "ERROR"
			if isErr != tt.wantErr {
				t.Errorf("ParseNeighborhood() error status = %v, want error = %v (resp=%v)", isErr, tt.wantErr, resp)
			}
		})
	}
}

func TestParseCheat(t *testing.T) {
	tests := []struct {
		name    string
		jsonMap map[string]interface{}
		wantErr bool
		want    bool
	}{
		{"absent defaults false", map[string]interface{}{}, false, false},
		{"1 is true", map[string]interface{}{"cheat": []string{"1"}}, false, true},
		{"0 is false", map[string]interface{}{"cheat": []string{"0"}}, false, false},
		{"invalid", map[string]interface{}{"cheat": []string{"x"}}, true, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, resp := ParseCheat(tt.jsonMap, freshResp())
			if got != tt.want {
				t.Errorf("ParseCheat() = %v, want %v", got, tt.want)
			}
			isErr := resp["Status"] == "ERROR"
			if isErr != tt.wantErr {
				t.Errorf("ParseCheat() error status = %v, want error = %v (resp=%v)", isErr, tt.wantErr, resp)
			}
		})
	}
}

func TestParseRowCol(t *testing.T) {
	tests := []struct {
		name    string
		jsonMap map[string]interface{}
		wantErr bool
		wantRow int
		wantCol int
	}{
		{"valid", map[string]interface{}{"row": []string{"1"}, "col": []string{"2"}}, false, 1, 2},
		{"missing row", map[string]interface{}{"col": []string{"2"}}, true, -1, -1},
		{"missing col", map[string]interface{}{"row": []string{"1"}}, true, -1, -1},
		{"invalid row", map[string]interface{}{"row": []string{"x"}, "col": []string{"2"}}, true, -1, -1},
		{"invalid col", map[string]interface{}{"row": []string{"1"}, "col": []string{"x"}}, true, -1, -1},
		{"no params at all (regression: used to panic)", map[string]interface{}{}, true, -1, -1},
		{"row overflow (strconv.ErrRange)", map[string]interface{}{"row": []string{"99999999999999999999"}, "col": []string{"2"}}, true, -1, -1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			row, col, resp := ParseRowCol(tt.jsonMap, freshResp())
			if row != tt.wantRow || col != tt.wantCol {
				t.Errorf("ParseRowCol() = (%d, %d), want (%d, %d)", row, col, tt.wantRow, tt.wantCol)
			}
			isErr := resp["Status"] == "ERROR"
			if isErr != tt.wantErr {
				t.Errorf("ParseRowCol() error status = %v, want error = %v (resp=%v)", isErr, tt.wantErr, resp)
			}
		})
	}
}

func TestBuildNeighborhoodFromConfig(t *testing.T) {
	config := &Config{
		ToggleSequence:          []bool{true, false, true},
		AvailableToggleSequence: []int{0, 4, 8},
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
		AvailableToggleSequence: []int{0, 4, 8},
	}

	got := BuildNeighborhoodFromConfig(config)
	want := []int{0}
	if !slices.Equal(got, want) {
		t.Errorf("BuildNeighborhoodFromConfig() = %v, want %v", got, want)
	}
}

func TestBuildToggleSequenceFromRequest(t *testing.T) {
	got := BuildToggleSequenceFromRequest([]int{0, 8}, []int{0, 4, 8})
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
	got := BuildToggleSequenceFromRequest([]int{0, 99}, []int{0, 4, 8})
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

func TestProcessRequestFormAndQuery(t *testing.T) {
	e := echo.New()

	form := url.Values{}
	form.Set("dim", "3")
	req := httptest.NewRequest(http.MethodPost, "/reset", strings.NewReader(form.Encode()))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	c := e.NewContext(req, httptest.NewRecorder())

	jsonMap := ProcessRequestForm(c)
	if v, ok := firstFormValue(jsonMap, "dim"); !ok || v != "3" {
		t.Errorf("ProcessRequestForm() dim = %v, %v, want \"3\", true", v, ok)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/switch?row=1&col=2", nil)
	c2 := e.NewContext(req2, httptest.NewRecorder())

	jsonMap2 := ProcessRequestQuery(c2)
	if v, ok := firstFormValue(jsonMap2, "row"); !ok || v != "1" {
		t.Errorf("ProcessRequestQuery() row = %v, %v, want \"1\", true", v, ok)
	}
	if v, ok := firstFormValue(jsonMap2, "col"); !ok || v != "2" {
		t.Errorf("ProcessRequestQuery() col = %v, %v, want \"2\", true", v, ok)
	}
}

// validConfig returns a configuration validateConfig accepts, for tests to break one
// field at a time.
func validConfig() Config {
	return Config{
		Port:                            "10000",
		Dim:                             3,
		ToggleSequence:                  []bool{true, true, false},
		AvailableToggleSequence:         []int{0, 4, 8},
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
