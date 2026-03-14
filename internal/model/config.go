package model

import (
	"errors"
	"net/url"
)

// Config holds the entire configuration for a comparison task.
type Config struct {
	Services   []string        `json:"services"`   // Base URLs, e.g., ["http://localhost:8080", "http://prod.api.com"]
	Route      string          `json:"route"`      // API Route, e.g., "/api/v1/users"
	Params     []Param         `json:"params"`     // List of parameters
	Rules      ComparisonRules `json:"rules"`      // Comparison rules
	Concurrent bool            `json:"concurrent"` // Whether to run different parameter combinations concurrently
}

// Validate checks if the configuration is valid.
func (c *Config) Validate() error {
	if len(c.Services) < 2 {
		return errors.New("at least two services are required for comparison")
	}
	for _, s := range c.Services {
		if _, err := url.ParseRequestURI(s); err != nil {
			return errors.New("invalid service URL: " + s)
		}
	}
	if c.Route == "" {
		return errors.New("route is required")
	}
	return nil
}

// Param defines a single request parameter.
type Param struct {
	Name      string   `json:"name"`
	Type      string   `json:"type"`       // "query" or "path"
	Source    string   `json:"source"`     // "manual" or "remote"
	Enums     []string `json:"enums"`      // List of possible values (manual)
	RemoteArg string   `json:"remote_arg"` // Argument for remote fetch (e.g., marketId)
}

// ComparisonRules defines how to compare the responses.
type ComparisonRules struct {
	// ArrayKeys maps a JSON path to an index field name.
	// Key: Path to array (e.g., "data.items").
	// Value: Field name to use as ID (e.g., "id").
	ArrayKeys map[string]string `json:"array_keys"`

	// Thresholds maps a JSON path to a numeric tolerance.
	// Key: Path to field (e.g., "data.items.price").
	// Value: Max allowed difference (e.g., 0.01).
	Thresholds map[string]float64 `json:"thresholds"`

	// IgnorePaths is a list of JSON paths to ignore during comparison.
	// Supports wildcards (e.g., "data.timestamp", "items.*.created_at").
	IgnorePaths []string `json:"ignore_paths"`

	// OnlyPaths is an optional list of JSON paths. If provided, ONLY these paths
	// (and their sub-paths) will be compared. Everything else is ignored.
	// Supports wildcards.
	OnlyPaths []string `json:"only_paths"`

	// MaxTimeDiffPercent is the maximum allowed difference in response time (percentage).
	// e.g., 20.0 means 20%. If 0, this check is disabled.
	MaxTimeDiffPercent float64 `json:"max_time_diff_percent"`

	// GlobalThreshold is the default numeric tolerance for all numeric fields.
	// If a specific path threshold is not defined, this value is used.
	// If 0, strict equality is enforced (unless a specific rule exists).
	GlobalThreshold float64 `json:"global_threshold"`
}
