// Package utils holds cross-cutting helpers shared by the rest of goSwitch:
// config loading/validation and structured logging setup.
package utils

import (
	"fmt"
	"log"
	"os"
	"slices"
	"strconv"

	"encoding/json"

	grid "goSwitch/modules/grid"
)

type Config struct {
	Port                    string `json:"Port"`
	Cheat                   bool   `json:"Cheat"`
	Dim                     int    `json:"Dim"`
	ToggleSequence          []bool `json:"ToggleSequence"`
	AvailableToggleSequence []int  `json:"AvailableToggleSequence"`

	// MaxSessions caps the number of concurrent per-client sessions.
	MaxSessions int `json:"MaxSessions"`
	// SessionTTLSeconds is the absolute max lifetime of a session from creation.
	SessionTTLSeconds int `json:"SessionTTLSeconds"`
	// SessionIdleTimeoutSeconds is the max allowed inactivity for a session, enforced
	// only when MaxSessions has been reached and a new session needs a slot.
	SessionIdleTimeoutSeconds int `json:"SessionIdleTimeoutSeconds"`
	// SessionWaitCheckIntervalSeconds is how often a waiting client is re-checked for
	// a freed-up slot while it holds open its SSE connection.
	SessionWaitCheckIntervalSeconds int `json:"SessionWaitCheckIntervalSeconds"`
	// MaxWaitingConnections caps how many clients can hold an open /wait SSE
	// connection at once, independent of MaxSessions -- without this, a client with no
	// real session could still hold an unbounded number of idle connections open.
	MaxWaitingConnections int `json:"MaxWaitingConnections"`

	// LogFilePath is where rotated log files are written.
	LogFilePath string `json:"LogFilePath"`
	// LogMaxSizeMB is the max size in megabytes a log file reaches before it's rotated.
	LogMaxSizeMB int `json:"LogMaxSizeMB"`
	// LogMaxBackups is the max number of rotated log files kept around.
	LogMaxBackups int `json:"LogMaxBackups"`
	// LogLevel is the minimum level logged: DEBUG, INFO, WARN (or WARNING), or ERROR,
	// case-insensitive. Overridable via the GOSWITCH_LOG_LEVEL environment variable.
	LogLevel string `json:"LogLevel"`

	// RateLimitRequestsPerSecond is the sustained per-client-IP request rate allowed.
	RateLimitRequestsPerSecond float64 `json:"RateLimitRequestsPerSecond"`
	// RateLimitBurst is the max number of requests a single client IP can make
	// in a short burst above the sustained rate.
	RateLimitBurst int `json:"RateLimitBurst"`

	// TrustProxyHeaders declares whether goSwitch is running behind a reverse proxy
	// (e.g. Render's edge) that terminates TLS and sets X-Forwarded-For/-Proto. When
	// true, those headers are trusted for client-IP-based rate limiting and for marking
	// the session cookie Secure. When false (the safe default, matching a bare local
	// `go run .`), they're ignored entirely so a direct, unproxied client can't spoof
	// them. Overridable per-deployment via the GOSWITCH_TRUST_PROXY_HEADERS environment
	// variable without editing this committed file.
	TrustProxyHeaders bool `json:"TrustProxyHeaders"`
}

// trustProxyHeadersEnvVar lets a deployment (e.g. Render, which sits behind exactly the
// kind of reverse proxy TrustProxyHeaders is about) override the committed config.json's
// value without needing a separate config file per environment.
const trustProxyHeadersEnvVar = "GOSWITCH_TRUST_PROXY_HEADERS"

// logLevelEnvVar overrides the committed LogLevel per deployment, e.g. DEBUG while
// investigating without editing config.json.
const logLevelEnvVar = "GOSWITCH_LOG_LEVEL"

// ParseJSONConfig loads the configuration at path (see loadConfig), exiting the process
// with the reason if it can't be loaded.
func ParseJSONConfig(path string) Config {
	config, err := loadConfig(path)
	if err != nil {
		log.Fatal("Error when loading config: ", err.Error())
	}
	return config
}

// loadConfig reads the JSON configuration at path, applies the environment overrides
// and validates the result. Unknown keys are rejected, so a misspelled key fails
// loudly instead of silently leaving its field at the zero value.
func loadConfig(path string) (Config, error) {
	jsonFile, err := os.Open(path) //nolint:gosec // path is a trusted, operator-supplied startup argument, not user input
	if err != nil {
		return Config{}, fmt.Errorf("opening %s: %w", path, err)
	}
	defer func() { _ = jsonFile.Close() }()

	var config Config
	decoder := json.NewDecoder(jsonFile)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return Config{}, fmt.Errorf("parsing %s: %w", path, err)
	}

	if err := applyEnvOverrides(&config); err != nil {
		return Config{}, err
	}
	if err := validateConfig(&config); err != nil {
		return Config{}, fmt.Errorf("validating %s: %w", path, err)
	}
	return config, nil
}

// applyEnvOverrides replaces config values with the deployment's environment
// variables, when set.
func applyEnvOverrides(config *Config) error {
	if raw, set := os.LookupEnv(trustProxyHeadersEnvVar); set {
		trust, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("parsing %s=%q: %w", trustProxyHeadersEnvVar, raw, err)
		}
		config.TrustProxyHeaders = trust
	}
	if raw, set := os.LookupEnv(logLevelEnvVar); set {
		if _, err := ParseLogLevel(raw); err != nil {
			return fmt.Errorf("parsing %s: %w", logLevelEnvVar, err)
		}
		config.LogLevel = raw
	}
	return nil
}

// validateConfig checks every field of config, returning an error that names the first
// offending field.
func validateConfig(config *Config) error {
	for _, validate := range []func(*Config) error{
		validatePort, validateGame, validateSessions, validateLogging, validateRateLimit,
	} {
		if err := validate(config); err != nil {
			return err
		}
	}
	return nil
}

// validatePort accepts a numeric port in [0, 65535]. 0 is valid: it is net.Listen's
// convention for "let the OS pick an ephemeral port", which the tests use.
func validatePort(config *Config) error {
	if config.Port == "" {
		return fmt.Errorf("'Port' must not be empty")
	}
	if port, err := strconv.Atoi(config.Port); err != nil || port < 0 || port > 65535 {
		return fmt.Errorf("'Port' must be a number in [0, 65535], got %q", config.Port)
	}
	return nil
}

// validateGame checks the default board size, the pattern list and the default
// neighborhood.
func validateGame(config *Config) error {
	if config.Dim < grid.MinDim || config.Dim > grid.MaxDim {
		return fmt.Errorf("'Dim' must be in [%d, %d], got %d", grid.MinDim, grid.MaxDim, config.Dim)
	}
	if err := validatePatterns(config.AvailableToggleSequence); err != nil {
		return err
	}
	return validateDefaultNeighborhood(config)
}

// validatePatterns checks the available patterns are supported, listed once each.
func validatePatterns(available []int) error {
	if len(available) == 0 {
		return fmt.Errorf("'AvailableToggleSequence' must not be empty")
	}
	for i, val := range available {
		if !slices.Contains(grid.SupportedPatterns, val) {
			return fmt.Errorf("'AvailableToggleSequence' value %d is not a supported pattern (must be one of %v)",
				val, grid.SupportedPatterns)
		}
		if slices.Contains(available[:i], val) {
			return fmt.Errorf("'AvailableToggleSequence' value %d is duplicated", val)
		}
	}
	return nil
}

// validateDefaultNeighborhood checks ToggleSequence picks a default neighborhood from
// AvailableToggleSequence on which a puzzle can be dealt at the default size.
func validateDefaultNeighborhood(config *Config) error {
	if len(config.ToggleSequence) != len(config.AvailableToggleSequence) {
		return fmt.Errorf("'ToggleSequence' (len %d) must match 'AvailableToggleSequence' (len %d)",
			len(config.ToggleSequence), len(config.AvailableToggleSequence))
	}
	// An empty default neighborhood makes every Switch a no-op: no board is winnable.
	if !slices.Contains(config.ToggleSequence, true) {
		return fmt.Errorf("'ToggleSequence' must enable at least one pattern")
	}
	neighborhood := BuildNeighborhoodFromConfig(config)
	if grid.Degenerate(config.Dim, neighborhood) {
		return fmt.Errorf("'Dim' %d with 'ToggleSequence' patterns %v flips every square at once: no puzzle can be dealt",
			config.Dim, neighborhood)
	}
	return nil
}

// validateSessions checks the session limits. The TTL is checked before the idle
// timeout, whose bound depends on it, so a bad TTL is reported as such.
func validateSessions(config *Config) error {
	for _, field := range []struct {
		name string
		val  int
	}{
		{"MaxSessions", config.MaxSessions},
		{"SessionTTLSeconds", config.SessionTTLSeconds},
		{"SessionWaitCheckIntervalSeconds", config.SessionWaitCheckIntervalSeconds},
		{"MaxWaitingConnections", config.MaxWaitingConnections},
	} {
		if err := atLeastOne(field.name, field.val); err != nil {
			return err
		}
	}

	if config.SessionIdleTimeoutSeconds < 1 || config.SessionIdleTimeoutSeconds > config.SessionTTLSeconds {
		return fmt.Errorf("'SessionIdleTimeoutSeconds' must be in [1, SessionTTLSeconds=%d], got %d",
			config.SessionTTLSeconds, config.SessionIdleTimeoutSeconds)
	}
	return nil
}

// validateLogging checks the log file settings and level.
func validateLogging(config *Config) error {
	if config.LogFilePath == "" {
		return fmt.Errorf("'LogFilePath' must not be empty")
	}
	if err := atLeastOne("LogMaxSizeMB", config.LogMaxSizeMB); err != nil {
		return err
	}
	if err := atLeastOne("LogMaxBackups", config.LogMaxBackups); err != nil {
		return err
	}
	if _, err := ParseLogLevel(config.LogLevel); err != nil {
		return fmt.Errorf("'LogLevel': %w", err)
	}
	return nil
}

// validateRateLimit checks the per-IP rate limiter settings.
func validateRateLimit(config *Config) error {
	if config.RateLimitRequestsPerSecond <= 0 {
		return fmt.Errorf("'RateLimitRequestsPerSecond' must be > 0, got %v", config.RateLimitRequestsPerSecond)
	}
	return atLeastOne("RateLimitBurst", config.RateLimitBurst)
}

// atLeastOne returns an error if val is below 1, naming the offending field.
func atLeastOne(name string, val int) error {
	if val < 1 {
		return fmt.Errorf("'%s' must be >= 1, got %d", name, val)
	}
	return nil
}

// BuildNeighborhoodFromConfig assumes len(config.ToggleSequence) >=
// len(config.AvailableToggleSequence), which validateConfig guarantees for any Config
// that's passed validation. Callers constructing a Config by hand (bypassing
// ParseJSONConfig/validateConfig) that violate this get a neighborhood built from
// however many entries are actually available, rather than a panic.
func BuildNeighborhoodFromConfig(config *Config) []int {
	neighborhood := make([]int, 0, len(config.AvailableToggleSequence))

	for idx, val := range config.AvailableToggleSequence {
		if idx >= len(config.ToggleSequence) {
			break
		}
		if config.ToggleSequence[idx] {
			neighborhood = append(neighborhood, val)
		}
	}

	return neighborhood
}

func BuildToggleSequenceFromRequest(neighborhood []int, availableToggleSequence []int) []bool {
	togglesequence := make([]bool, 0, len(availableToggleSequence))

	for _, val := range availableToggleSequence {
		valFound := false

		for _, neigh := range neighborhood {
			valFound = val == neigh
			if valFound {
				break
			}
		}

		togglesequence = append(togglesequence, valFound)
	}

	return togglesequence
}
