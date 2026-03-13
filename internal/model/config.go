package model

// Config holds the entire configuration for a comparison task.
type Config struct {
	Services   []string        `json:"services"`   // Base URLs, e.g., ["http://localhost:8080", "http://prod.api.com"]
	Route      string          `json:"route"`      // API Route, e.g., "/api/v1/users"
	Params     []Param         `json:"params"`     // List of parameters
	Rules      ComparisonRules `json:"rules"`      // Comparison rules
	Concurrent bool            `json:"concurrent"` // Whether to run different parameter combinations concurrently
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
}
