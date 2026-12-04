// Package config loads goSwitch's JSON configuration, applies its environment
// overrides and validates every field.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"

	grid "goSwitch/modules/grid"
	logging "goSwitch/modules/logging"
)

// Config is goSwitch's configuration: config.json after the environment overrides.
// Load returns it validated; see README for what each key controls.
type Config struct {
	// Port is the TCP port to listen on; overridden by PORT.
	Port string `json:"Port"`
	// Cheat shows the dealt solution on new sessions' pages.
	Cheat bool `json:"Cheat"`
	// Dim is new sessions' board size, in [grid.MinDim, grid.MaxDim].
	Dim int `json:"Dim"`
	// ToggleSequence holds, per AvailableToggleSequence entry, whether new sessions use
	// that pattern.
	ToggleSequence []bool `json:"ToggleSequence"`
	// AvailableToggleSequence lists the patterns players can pick (grid.SupportedPatterns
	// values).
	AvailableToggleSequence []int `json:"AvailableToggleSequence"`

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
	// Level is LogLevel parsed, set by Load once LogLevel is validated.
	Level slog.Level `json:"-"`

	// RateLimitRequestsPerSecond is the sustained per-client-IP request rate allowed.
	RateLimitRequestsPerSecond float64 `json:"RateLimitRequestsPerSecond"`
	// RateLimitBurst is the max number of requests a single client IP can make
	// in a short burst above the sustained rate.
	RateLimitBurst int `json:"RateLimitBurst"`

	// TrustProxyHeaders declares that goSwitch runs behind a reverse proxy (e.g.
	// Render's edge) that terminates TLS and sets X-Forwarded-For/-Proto: those headers
	// are then trusted for per-IP rate limiting and the cookie's Secure flag. When false
	// (the default) they are ignored, so a direct client cannot spoof them. Overridden
	// by GOSWITCH_TRUST_PROXY_HEADERS.
	TrustProxyHeaders bool `json:"TrustProxyHeaders"`

	// envSources maps each key an environment variable overrode to that variable, so a
	// validation error names what the operator actually set.
	envSources map[string]string
}

// trustProxyHeadersEnvVar overrides TrustProxyHeaders per deployment, e.g. on Render,
// without a config file per environment.
const trustProxyHeadersEnvVar = "GOSWITCH_TRUST_PROXY_HEADERS"

// logLevelEnvVar overrides the committed LogLevel per deployment, e.g. DEBUG while
// investigating without editing config.json.
const logLevelEnvVar = "GOSWITCH_LOG_LEVEL"

// portEnvVar is the listening port hosting platforms such as Render set for the
// service; it overrides Port so the app listens where the platform routes traffic.
const portEnvVar = "PORT"

// Load reads the JSON configuration at path, applies the environment overrides
// and validates the result. Unknown keys are rejected, so a misspelled key fails
// loudly instead of silently leaving its field at the zero value.
func Load(path string) (Config, error) {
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
// variables, when set. Port and LogLevel are only assigned, and validated with the
// rest of the file; TrustProxyHeaders has to be parsed to be assigned. An empty PORT
// counts as unset, like a shell's "PORT=" meant to clear it.
func applyEnvOverrides(config *Config) error {
	config.envSources = make(map[string]string)
	if raw := os.Getenv(portEnvVar); raw != "" {
		config.Port = raw
		config.envSources[keyPort] = portEnvVar
	}
	if raw, set := os.LookupEnv(trustProxyHeadersEnvVar); set {
		trust, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("parsing %s=%q: %w", trustProxyHeadersEnvVar, raw, err)
		}
		config.TrustProxyHeaders = trust
	}
	if raw, set := os.LookupEnv(logLevelEnvVar); set {
		config.LogLevel = raw
		config.envSources[keyLogLevel] = logLevelEnvVar
	}
	return nil
}

// Keys whose value an environment variable can supply, so their errors name the source.
const (
	keyPort     = "Port"
	keyLogLevel = "LogLevel"
)

// source names where key's value came from, for an error message: the environment
// variable that overrode it, or the quoted config key.
func (c *Config) source(key string) string {
	if envVar, overridden := c.envSources[key]; overridden {
		return envVar
	}
	return "'" + key + "'"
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

// validatePort checks Port (see checkPort).
func validatePort(config *Config) error {
	if err := checkPort(config.Port); err != nil {
		return fmt.Errorf("%s %w", config.source(keyPort), err)
	}
	return nil
}

// checkPort accepts a numeric port in [0, 65535]. 0 is valid: it is net.Listen's
// convention for "let the OS pick an ephemeral port", which the tests use.
func checkPort(port string) error {
	if port == "" {
		return errors.New("must not be empty")
	}
	if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 {
		return fmt.Errorf("must be a number in [0, 65535], got %q", port)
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
		return errors.New("'AvailableToggleSequence' must not be empty")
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
		return errors.New("'ToggleSequence' must enable at least one pattern")
	}
	neighborhood := config.DefaultNeighborhood()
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

// validateLogging checks the log file settings and level, and stores the parsed level
// in Level.
func validateLogging(config *Config) error {
	if config.LogFilePath == "" {
		return errors.New("'LogFilePath' must not be empty")
	}
	if err := atLeastOne("LogMaxSizeMB", config.LogMaxSizeMB); err != nil {
		return err
	}
	if err := atLeastOne("LogMaxBackups", config.LogMaxBackups); err != nil {
		return err
	}
	level, err := logging.ParseLevel(config.LogLevel)
	if err != nil {
		return fmt.Errorf("%s: %w", config.source(keyLogLevel), err)
	}
	config.Level = level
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

// DefaultNeighborhood returns the patterns ToggleSequence enables for new sessions.
// Validation guarantees ToggleSequence and AvailableToggleSequence have the same
// length; for a Config built by hand that breaks this, only the entries both share
// count, rather than a panic.
func (c *Config) DefaultNeighborhood() []int {
	neighborhood := make([]int, 0, len(c.AvailableToggleSequence))
	for idx, val := range c.AvailableToggleSequence {
		if idx < len(c.ToggleSequence) && c.ToggleSequence[idx] {
			neighborhood = append(neighborhood, val)
		}
	}
	return neighborhood
}
