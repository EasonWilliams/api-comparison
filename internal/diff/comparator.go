package diff

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"

	"api-comparison/internal/model"
)

// Comparator holds the rules for comparison.
type Comparator struct {
	Rules model.ComparisonRules
	// cache for wildcard matches could be added here if performance is critical
	ignoreCache sync.Map
}

// NewComparator creates a new comparator with the given rules.
func NewComparator(rules model.ComparisonRules) *Comparator {
	// Normalize rules: support "." as alias for root path ""
	if val, ok := rules.ArrayKeys["."]; ok {
		if rules.ArrayKeys == nil {
			rules.ArrayKeys = make(map[string]string)
		}
		rules.ArrayKeys[""] = val
	}
	return &Comparator{Rules: rules}
}

// CompareJSON compares two JSON byte slices based on rules.
func CompareJSON(json1, json2 []byte, rules model.ComparisonRules) ([]model.DiffItem, error) {
	c := NewComparator(rules)

	var v1, v2 any
	if len(json1) == 0 {
		return []model.DiffItem{{Path: "", Message: "Response 1 is empty"}}, nil
	}
	if len(json2) == 0 {
		return []model.DiffItem{{Path: "", Message: "Response 2 is empty"}}, nil
	}

	if err := json.Unmarshal(json1, &v1); err != nil {
		return nil, fmt.Errorf("failed to parse JSON 1: %w (body: %s)", err, truncate(string(json1), 50))
	}
	if err := json.Unmarshal(json2, &v2); err != nil {
		return nil, fmt.Errorf("failed to parse JSON 2: %w (body: %s)", err, truncate(string(json2), 50))
	}

	return c.compareRecursive(v1, v2, ""), nil
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

func (c *Comparator) compareRecursive(v1, v2 any, path string) []model.DiffItem {
	var diffs []model.DiffItem

	// Check for Ignore
	if c.isIgnored(path) {
		return nil
	}

	// Handle nil
	if v1 == nil && v2 == nil {
		return nil
	}
	if v1 == nil || v2 == nil {
		return []model.DiffItem{{Path: path, Value1: v1, Value2: v2, Message: "One value is nil"}}
	}

	// Type check (after nil check)
	t1 := reflect.TypeOf(v1)
	t2 := reflect.TypeOf(v2)
	if t1.Kind() != t2.Kind() {
		// Attempt numeric conversion (int vs float) if both are numbers
		if isNumber(v1) && isNumber(v2) {
			// Fall through to scalar comparison
		} else {
			return []model.DiffItem{{Path: path, Value1: v1, Value2: v2, Message: fmt.Sprintf("Type mismatch: %v vs %v", t1, t2)}}
		}
	}

	switch val1 := v1.(type) {
	case map[string]any:
		val2, ok := v2.(map[string]any)
		if !ok {
			return []model.DiffItem{{Path: path, Value1: v1, Value2: v2, Message: fmt.Sprintf("Type mismatch (map expected, got %T)", v2)}}
		}
		diffs = append(diffs, c.compareMap(val1, val2, path)...)

	case []any:
		val2, ok := v2.([]any)
		if !ok {
			return []model.DiffItem{{Path: path, Value1: v1, Value2: v2, Message: fmt.Sprintf("Type mismatch (array expected, got %T)", v2)}}
		}
		diffs = append(diffs, c.compareArray(val1, val2, path)...)

	default:
		// Scalar comparison
		diffs = append(diffs, c.compareScalar(val1, v2, path)...)
	}

	return diffs
}

func (c *Comparator) compareMap(val1, val2 map[string]any, path string) []model.DiffItem {
	var diffs []model.DiffItem

	// Check keys in val1
	for k, child1 := range val1 {
		childPath := appendPath(path, k)
		if child2, ok := val2[k]; ok {
			diffs = append(diffs, c.compareRecursive(child1, child2, childPath)...)
		} else {
			if !c.isIgnored(childPath) {
				diffs = append(diffs, model.DiffItem{Path: childPath, Value1: child1, Value2: nil, Message: "Missing key in Response 2"})
			}
		}
	}
	// Check keys in val2 that are missing in val1
	for k, child2 := range val2 {
		if _, ok := val1[k]; !ok {
			childPath := appendPath(path, k)
			if !c.isIgnored(childPath) {
				diffs = append(diffs, model.DiffItem{Path: childPath, Value1: nil, Value2: child2, Message: "Missing key in Response 1"})
			}
		}
	}
	return diffs
}

func (c *Comparator) compareArray(val1, val2 []any, path string) []model.DiffItem {
	var diffs []model.DiffItem

	// Check for alignment rule
	indexField := c.getRuleForPath(path)

	if indexField == "" {
		// Default: Compare by index
		maxLen := len(val1)
		if len(val2) > maxLen {
			maxLen = len(val2)
		}
		for i := 0; i < maxLen; i++ {
			childPath := fmt.Sprintf("%s[%d]", path, i)
			if i < len(val1) && i < len(val2) {
				diffs = append(diffs, c.compareRecursive(val1[i], val2[i], childPath)...)
			} else if i < len(val1) {
				if !c.isIgnored(childPath) {
					diffs = append(diffs, model.DiffItem{Path: childPath, Value1: val1[i], Value2: nil, Message: "Array element missing in Response 2"})
				}
			} else {
				if !c.isIgnored(childPath) {
					diffs = append(diffs, model.DiffItem{Path: childPath, Value1: nil, Value2: val2[i], Message: "Array element missing in Response 1"})
				}
			}
		}
	} else {
		// Align by Index Field
		diffs = append(diffs, c.compareArrayKeyed(val1, val2, path, indexField)...)
	}
	return diffs
}

func (c *Comparator) compareArrayKeyed(val1, val2 []any, path, indexField string) []model.DiffItem {
	var diffs []model.DiffItem

	isNumericIndex := false
	if _, err := strconv.Atoi(indexField); err == nil {
		isNumericIndex = true
	}

	map1, err1 := mapArrayByIndex(val1, indexField, isNumericIndex)
	map2, err2 := mapArrayByIndex(val2, indexField, isNumericIndex)

	if err1 != nil || err2 != nil {
		// Fallback to index comparison if keying fails?
		// Or just error out. Error out is safer to alert user config is wrong.
		// But let's log it as a diff item.
		msg := ""
		if err1 != nil {
			msg += fmt.Sprintf("Resp1: %v; ", err1)
		}
		if err2 != nil {
			msg += fmt.Sprintf("Resp2: %v", err2)
		}
		diffs = append(diffs, model.DiffItem{Path: path, Message: fmt.Sprintf("Failed to align array by '%s': %s", indexField, msg)})
		return diffs
	}

	// Collect all keys
	allKeys := make(map[string]struct{})
	for k := range map1 {
		allKeys[k] = struct{}{}
	}
	for k := range map2 {
		allKeys[k] = struct{}{}
	}

	// Sort keys for deterministic output
	var sortedKeys []string
	for k := range allKeys {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)

	for _, k := range sortedKeys {
		item1, ok1 := map1[k]
		item2, ok2 := map2[k]
		// Using bracket notation for keyed path: items[id=101]
		childPath := fmt.Sprintf("%s[%s=%s]", path, indexField, k)

		if ok1 && ok2 {
			diffs = append(diffs, c.compareRecursive(item1, item2, childPath)...)
		} else if ok1 {
			if !c.isIgnored(childPath) {
				diffs = append(diffs, model.DiffItem{Path: childPath, Value1: item1, Value2: nil, Message: "Item missing in Response 2"})
			}
		} else {
			if !c.isIgnored(childPath) {
				diffs = append(diffs, model.DiffItem{Path: childPath, Value1: nil, Value2: item2, Message: "Item missing in Response 1"})
			}
		}
	}
	return diffs
}

func (c *Comparator) compareScalar(val1, val2 any, path string) []model.DiffItem {
	var diffs []model.DiffItem

	if isNumber(val1) && isNumber(val2) {
		n1 := toFloat(val1)
		n2 := toFloat(val2)

		tVal, hasThreshold := c.getThresholdRule(path)
		diff := math.Abs(n1 - n2)

		if hasThreshold {
			if diff > tVal {
				diffs = append(diffs, model.DiffItem{
					Path: path, Value1: val1, Value2: val2,
					Message:   fmt.Sprintf("Diff %f > Threshold %f", diff, tVal),
					Threshold: fmt.Sprintf("%f", tVal),
				})
			}
		} else {
			if n1 != n2 {
				// For exact match, we should be careful with float precision
				// But user didn't ask for threshold, so strict equality is expected?
				// Actually, JSON unmarshal uses float64.
				// Let's use a tiny epsilon by default? No, strict is safer.
				diffs = append(diffs, model.DiffItem{Path: path, Value1: val1, Value2: val2, Message: "Numeric mismatch"})
			}
		}
	} else {
		if val1 != val2 {
			diffs = append(diffs, model.DiffItem{Path: path, Value1: val1, Value2: val2, Message: "Value mismatch"})
		}
	}
	return diffs
}

// Helpers

func appendPath(base, current string) string {
	if base == "" {
		return current
	}
	return base + "." + current
}

func (c *Comparator) getRuleForPath(path string) string {
	if val, ok := c.Rules.ArrayKeys[path]; ok {
		return val
	}
	// Wildcard check
	for pattern, val := range c.Rules.ArrayKeys {
		if strings.Contains(pattern, "*") && matchWildcard(pattern, path) {
			return val
		}
	}
	return ""
}

func (c *Comparator) getThresholdRule(path string) (float64, bool) {
	if val, ok := c.Rules.Thresholds[path]; ok {
		return val, true
	}
	for pattern, val := range c.Rules.Thresholds {
		if strings.Contains(pattern, "*") && matchWildcard(pattern, path) {
			return val, true
		}
	}
	return 0, false
}

func (c *Comparator) isIgnored(path string) bool {
	if len(c.Rules.IgnorePaths) == 0 {
		return false
	}
	// Optimization: could cache results for repeated path checks
	if cached, ok := c.ignoreCache.Load(path); ok {
		return cached.(bool)
	}

	result := false
	for _, pattern := range c.Rules.IgnorePaths {
		if pattern == path {
			result = true
			break
		}
		if strings.Contains(pattern, "*") && matchWildcard(pattern, path) {
			result = true
			break
		}
	}
	c.ignoreCache.Store(path, result)
	return result
}

// matchWildcard supports simple '*' matching any single path segment.
// It handles array indices like [0] or [id=1] as segments.
func matchWildcard(pattern, path string) bool {
	normPath := normalizePath(path)

	pParts := strings.Split(pattern, ".")
	pathParts := strings.Split(normPath, ".")

	if len(pParts) != len(pathParts) {
		return false
	}

	for i, part := range pParts {
		if part == "*" {
			continue
		}
		if part != pathParts[i] {
			return false
		}
	}
	return true
}

func normalizePath(path string) string {
	// Convert [xxx] to .xxx to simplify matching
	var sb strings.Builder
	inBracket := false

	for i := 0; i < len(path); i++ {
		char := path[i]
		if char == '[' {
			inBracket = true
			sb.WriteByte('.')
			continue
		}
		if char == ']' {
			inBracket = false
			continue
		}

		if inBracket {
			// Extract value after '=' if present, or whole content
			// e.g. "id=1" -> "1"
			start := i
			for i < len(path) && path[i] != ']' {
				i++
			}
			content := path[start:i]
			if idx := strings.IndexByte(content, '='); idx != -1 {
				sb.WriteString(content[idx+1:])
			} else {
				sb.WriteString(content)
			}
			i-- // Backtrack
		} else {
			sb.WriteByte(char)
		}
	}
	return sb.String()
}

func mapArrayByIndex(arr []any, indexField string, isNumeric bool) (map[string]any, error) {
	result := make(map[string]any)
	for _, item := range arr {
		var idVal any

		if isNumeric {
			list, ok := item.([]any)
			if !ok {
				return nil, fmt.Errorf("element not array")
			}
			idx, _ := strconv.Atoi(indexField)
			if idx < 0 || idx >= len(list) {
				return nil, fmt.Errorf("index out of bounds")
			}
			idVal = list[idx]
		} else {
			obj, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("element not object")
			}
			var found bool
			idVal, found = obj[indexField]
			if !found {
				return nil, fmt.Errorf("field '%s' not found", indexField)
			}
		}
		key := fmt.Sprintf("%v", idVal)
		result[key] = item
	}
	return result, nil
}

func isNumber(v any) bool {
	switch v.(type) {
	case float64, float32, int, int64, int32:
		return true
	}
	return false
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case int32:
		return float64(n)
	}
	return 0
}
