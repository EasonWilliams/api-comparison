package model

// ComparisonResult represents the outcome of a full comparison run.
type ComparisonResult struct {
	Timestamp     string       `json:"timestamp"` // Time when report was generated
	TotalRequests int          `json:"total_requests"`
	FailedCount   int          `json:"failed_count"`
	ErrorRate     float64      `json:"error_rate"`
	Diffs         []DiffDetail `json:"diffs"`
}

// DiffDetail represents a single discrepancy found.
type DiffDetail struct {
	Params    map[string]string `json:"params"`    // Parameters used for this request
	URLs      map[string]string `json:"urls"`      // Service Base URL -> Full Request URL
	Responses map[string]string `json:"responses"` // URL -> Response Body (truncated if too long)
	Details   []DiffItem        `json:"details"`   // List of specific field differences
}

// DiffItem represents a specific field difference.
type DiffItem struct {
	Path      string `json:"path"`
	Value1    any    `json:"value1"`
	Value2    any    `json:"value2"`
	Message   string `json:"message"`
	Threshold string `json:"threshold,omitempty"` // Description of threshold if applicable
}
