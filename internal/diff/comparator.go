package diff

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"api-comparison/internal/model"
)

// CompareJSON compares two JSON byte slices based on rules.
func CompareJSON(json1, json2 []byte, rules model.ComparisonRules) ([]model.DiffItem, error) {
	// Normalize rules: support "." as alias for root path ""
	if val, ok := rules.ArrayKeys["."]; ok {
		if rules.ArrayKeys == nil {
			rules.ArrayKeys = make(map[string]string)
		}
		rules.ArrayKeys[""] = val
	}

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

	return compareRecursive(v1, v2, "", rules), nil
}

func truncate(s string, max int) string {
	// Clean up string: remove newlines/tabs for display
	clean := strings.ReplaceAll(s, "\n", " ")
	clean = strings.ReplaceAll(clean, "\r", "")
	clean = strings.ReplaceAll(clean, "\t", " ")

	if len(clean) > max {
		return clean[:max] + "..."
	}
	return clean
}

func compareRecursive(v1, v2 any, path string, rules model.ComparisonRules) []model.DiffItem {
	var diffs []model.DiffItem

	// Handle nil
	if v1 == nil && v2 == nil {
		return nil
	}
	if v1 == nil || v2 == nil {
		return []model.DiffItem{{Path: path, Value1: v1, Value2: v2, Message: "One value is nil"}}
	}

	// Check for Ignore
	if isIgnored(path, rules.IgnorePaths) {
		return nil
	}

	// Type check
	t1 := reflect.TypeOf(v1)
	t2 := reflect.TypeOf(v2)
	if t1.Kind() != t2.Kind() {
		return []model.DiffItem{{Path: path, Value1: v1, Value2: v2, Message: fmt.Sprintf("Type mismatch: %v vs %v", t1, t2)}}
	}

	switch val1 := v1.(type) {
	case map[string]any:
		val2, ok := v2.(map[string]any)
		if !ok {
			return []model.DiffItem{{Path: path, Value1: v1, Value2: v2, Message: fmt.Sprintf("Type mismatch (map expected, got %T)", v2)}}
		}
		// Check keys in val1
		for k, child1 := range val1 {
			childPath := appendPath(path, k)
			if child2, ok := val2[k]; ok {
				diffs = append(diffs, compareRecursive(child1, child2, childPath, rules)...)
			} else {
				// Only report missing if not ignored
				if !isIgnored(childPath, rules.IgnorePaths) {
					diffs = append(diffs, model.DiffItem{Path: childPath, Value1: child1, Value2: nil, Message: "Missing key in Response 2"})
				}
			}
		}
		// Check keys in val2 that are missing in val1
		for k, child2 := range val2 {
			if _, ok := val1[k]; !ok {
				childPath := appendPath(path, k)
				if !isIgnored(childPath, rules.IgnorePaths) {
					diffs = append(diffs, model.DiffItem{Path: childPath, Value1: nil, Value2: child2, Message: "Missing key in Response 1"})
				}
			}
		}

	case []any:
		val2, ok := v2.([]any)
		if !ok {
			return []model.DiffItem{{Path: path, Value1: v1, Value2: v2, Message: fmt.Sprintf("Type mismatch (array expected, got %T)", v2)}}
		}
		// Array handling with index field
		// Check for wildcard rule first, then exact path
		indexField := getRuleForPath(rules.ArrayKeys, path)

		if indexField == "" {
			// Fallback: Compare by index
			maxLen := len(val1)
			if len(val2) > maxLen {
				maxLen = len(val2)
			}
			for i := 0; i < maxLen; i++ {
				childPath := fmt.Sprintf("%s[%d]", path, i)
				if i < len(val1) && i < len(val2) {
					diffs = append(diffs, compareRecursive(val1[i], val2[i], childPath, rules)...)
				} else if i < len(val1) {
					if !isIgnored(childPath, rules.IgnorePaths) {
						diffs = append(diffs, model.DiffItem{Path: childPath, Value1: val1[i], Value2: nil, Message: "Array element missing in Response 2"})
					}
				} else {
					if !isIgnored(childPath, rules.IgnorePaths) {
						diffs = append(diffs, model.DiffItem{Path: childPath, Value1: nil, Value2: val2[i], Message: "Array element missing in Response 1"})
					}
				}
			}
		} else {
			// Align by Index Field
			// Check if indexField is a numeric string (e.g. "0", "1")
			isNumericIndex := false
			if _, err := strconv.Atoi(indexField); err == nil {
				isNumericIndex = true
			}

			map1, err1 := mapArrayByIndex(val1, indexField, isNumericIndex)
			map2, err2 := mapArrayByIndex(val2, indexField, isNumericIndex)

			if err1 != nil || err2 != nil {
				// Failed to index, fallback or error
				diffs = append(diffs, model.DiffItem{Path: path, Message: fmt.Sprintf("Failed to index array by '%s': %v, %v", indexField, err1, err2)})
				return diffs
			}

			// Compare common keys
			allKeys := make(map[string]bool)
			for k := range map1 {
				allKeys[k] = true
			}
			for k := range map2 {
				allKeys[k] = true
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
				// Construct path using the ID value, e.g., data.items[id=123]
				childPath := fmt.Sprintf("%s[%s=%s]", path, indexField, k)

				if ok1 && ok2 {
					diffs = append(diffs, compareRecursive(item1, item2, childPath, rules)...)
				} else if ok1 {
					if !isIgnored(childPath, rules.IgnorePaths) {
						diffs = append(diffs, model.DiffItem{Path: childPath, Value1: item1, Value2: nil, Message: "Item missing in Response 2"})
					}
				} else {
					if !isIgnored(childPath, rules.IgnorePaths) {
						diffs = append(diffs, model.DiffItem{Path: childPath, Value1: nil, Value2: item2, Message: "Item missing in Response 1"})
					}
				}
			}
		}

	default:
		// Scalar comparison
		// Check numeric threshold
		if isNumber(val1) && isNumber(v2) {
			n1 := toFloat(val1)
			n2 := toFloat(v2)

			// Check threshold using helper
			// threshold := getThresholdForPath(rules.Thresholds, path) // Removed unused call
			diff := math.Abs(n1 - n2)

			tVal, hasThreshold := getThresholdRule(rules.Thresholds, path)

			if hasThreshold {
				if diff > tVal {
					diffs = append(diffs, model.DiffItem{
						Path: path, Value1: val1, Value2: v2,
						Message:   fmt.Sprintf("Diff %f > Threshold %f", diff, tVal),
						Threshold: fmt.Sprintf("%f", tVal),
					})
				}
			} else {
				if n1 != n2 { // Exact match if no threshold
					diffs = append(diffs, model.DiffItem{Path: path, Value1: val1, Value2: v2, Message: "Numeric mismatch (exact)"})
				}
			}
		} else {
			// String/Bool/Other
			if val1 != v2 {
				diffs = append(diffs, model.DiffItem{Path: path, Value1: val1, Value2: v2, Message: "Value mismatch"})
			}
		}
	}

	return diffs
}

func appendPath(base, current string) string {
	if base == "" {
		return current
	}
	return base + "." + current
}

// Helper to find rule matching path, supporting wildcards
// Rule: exact match > wildcard match (longest prefix match)
func getRuleForPath(rules map[string]string, path string) string {
	if val, ok := rules[path]; ok {
		return val
	}

	// Try regex matching for wildcards
	// To optimize, maybe we should iterate rules and match against path
	// Convert glob-like rules to regex?
	// Simple wildcard: "items.*.price" matches "items[0].price"
	// Current path format for array: items[0], items[1]
	// Users configure: "items.*" or "items"

	// Let's implement a simple wildcard matcher where '*' matches any array index segment `[\d+]` or `[id=val]`
	// Example path: "items[0].sub[1].val"
	// User rule: "items.*.sub.*.val"

	// Strategy: Convert real path to a generic path where all `[...]` are replaced by `.*` or `*`
	// Actually, Fyne/users might prefer simpler notation.
	// Let's support standard map lookup first.
	// Then iterate keys with '*'

	for pattern, val := range rules {
		if strings.Contains(pattern, "*") {
			if matchWildcard(pattern, path) {
				return val
			}
		}
	}
	return ""
}

func getThresholdRule(rules map[string]float64, path string) (float64, bool) {
	if val, ok := rules[path]; ok {
		return val, true
	}
	for pattern, val := range rules {
		if strings.Contains(pattern, "*") {
			if matchWildcard(pattern, path) {
				return val, true
			}
		}
	}
	return 0, false
}

// matchWildcard checks if path matches pattern.
// Pattern: "items.*.price"
// Path: "items[0].price" or "items[id=1].price"
// Logic: Replace `\[[^\]]+\]` in path with `.*` or `*` then match?
// Or better: Replace `*` in pattern with regex `(?:\[[^\]]+\]|\.[^.]+)` ?
// Let's simplify: `*` in pattern matches any single path segment or array index.
//
// Implementation:
// 1. Split pattern and path by '.'
// 2. But array indices are part of the string in our recursive path building: "items[0]" is one segment? No, "items" then child...
// Wait, appendPath adds "."
// "items" -> "items[0]" -> "items[0].price"
// So path is "items[0].price"
// Pattern "items.*.price" should match.
//
// Regex approach:
// Escape pattern special chars except '*'
// Replace '*' with `(?:\[[^\]]+\]|\.[^.]+)` ???
//
// Let's try a robust regex conversion for the pattern.
// `.` in pattern should match `.` literal.
// `*` should match `(\[[^\]]+\]|\.[^.]+)` ?
// Actually, usually `*` means "any array index" in this context.
// Let's assume user writes "items.*.price" to match "items[0].price".
// The `.` in pattern matches the dot in path?
// Path: "items[0].price"
// Pattern: "items.*.price" -> Regex: `^items\[[^\]]+\].price$` ?
// Pattern: "items.*" -> `^items\[[^\]]+\]$`
//
// Improved logic:
// Convert pattern to regex:
// 1. Escape `.` -> `\.`
// 2. Replace `*` -> `(\[[^\]]+\])`  (Matches [0], [id=1], etc.)
//
// Example: "items.*.price" -> `^items(\[[^\]]+\])\.price$`
// Matches "items[0].price" -> Yes.
func matchWildcard(pattern, path string) bool {
	// Escape meta characters
	regexStr := regexp.QuoteMeta(pattern)
	// Unescape * (it was escaped to \* by QuoteMeta)
	regexStr = strings.ReplaceAll(regexStr, "\\*", `(\[[^\]]+\])`)
	regexStr = "^" + regexStr + "$"

	// Fix for array indices in path: "items[0]" vs pattern "items.*"
	// The path construction uses [index]. The regex above expects [index].
	// This should work for "items[0]".

	// BUT, what about scalar array access?
	// Path for array of array: "items[0][1]" (index 0 of outer, index 1 of inner)
	// Pattern "items.*.1"
	// Regex: "^items(\[[^\]]+\])\.1$"
	// Path "items[0][1]" does NOT match because of the dot in regex vs no dot in path?
	// Wait, recursive call:
	// items -> items[0] -> items[0][1] ??
	// No, look at recursive call:
	// childPath := fmt.Sprintf("%s[%d]", path, i)
	// OR childPath := fmt.Sprintf("%s[%s=%s]", path, indexField, k)

	// So path is constructed with brackets directly attached.
	// appendPath adds a dot for map keys: base + "." + current

	// Let's trace "items.*.1" matching "items[0][1]"
	// Path construction:
	// Root -> "items" (map key) -> "items[0]" (array idx) -> "items[0][1]" (inner array idx)

	// Pattern "items.*.1"
	// User intends: items -> wildcard -> index 1
	// The pattern implies dot separators.
	// But the path has brackets.

	// We need to flexible match dot-or-bracket transitions?
	// Or user should write "items[*][1]"? No, that's complex.
	// Let's make ".*." match "[\d+]" or "[id=val]"

	// Let's normalize the path for matching?
	// Replace all `[...]` with `.*` ? No.

	// Adjust regex generation:
	// We want `.` in pattern to match `.` OR `[` (start of index)?
	// Pattern: "items.*.1"
	// Path: "items[0][1]"
	// "items" matches "items"
	// "." matches "" (implied before [) ??
	// "*" matches "[0]"
	// "." matches "" (implied before [) ??
	// "1" matches "[1]" ?? No, "1" is the index?

	// Wait, the inner array index IS generated as [1].
	// So path is "items[0][1]".

	// If user writes "items.*.1", they mean key "1" or index "1".
	// But for array, index is wrapped in [].
	// So "items[0][1]" ends with "[1]".

	// Issue: User writes "1" (field name style) but path has "[1]" (array index style).
	// We should support "items.*.1" matching "items[0][1]".

	// Strategy:
	// 1. Normalize Path for matching: convert `[x]` to `.x`?
	//    "items[0][1]" -> "items.0.1"
	//    "items[id=val][1]" -> "items.val.1" (if we ignore key name)
	//    This makes matching against "items.*.1" easy.

	pathNormalized := normalizePath(path)

	// Now standard wildcard match
	regexStr = regexp.QuoteMeta(pattern)
	regexStr = strings.ReplaceAll(regexStr, "\\*", `[^.]+`) // * matches any segment
	regexStr = "^" + regexStr + "$"

	matched, _ := regexp.MatchString(regexStr, pathNormalized)
	return matched
}

func normalizePath(path string) string {
	// Convert "items[0]" -> "items.0"
	// Convert "items[id=123]" -> "items.123"
	// Convert "items[0][1]" -> "items.0.1"

	// Regex to find `\[(.*?)\]`
	re := regexp.MustCompile(`\[(.*?)\]`)

	res := re.ReplaceAllStringFunc(path, func(match string) string {
		// match is like "[0]" or "[id=123]"
		content := match[1 : len(match)-1]
		if strings.Contains(content, "=") {
			parts := strings.Split(content, "=")
			if len(parts) == 2 {
				return "." + parts[1]
			}
		}
		return "." + content
	})

	// Remove leading dot if path started with [
	// e.g. path="[0]" -> ".0"
	// But our path usually starts with root key.
	// If root array: path="[0]" -> ".0"
	// pattern=".*.val" -> ".0.val" ?
	// pattern for root array usually ".*" or just "*"

	return res
}

func mapArrayByIndex(arr []any, indexField string, isNumeric bool) (map[string]any, error) {
	result := make(map[string]any)
	for _, item := range arr {
		var idVal any

		if isNumeric {
			// Array-based item (e.g. ["2023-01-01", 100])
			// indexField should be "0", "1", etc.
			list, ok := item.([]any)
			if !ok {
				// Handle case where item might not be []any but we expected array
				// Actually, json unmarshal into any might produce []any for arrays.
				return nil, fmt.Errorf("array element is not an array (got %T), cannot use numeric index '%s'", item, indexField)
			}
			idx, _ := strconv.Atoi(indexField)
			if idx < 0 || idx >= len(list) {
				return nil, fmt.Errorf("index %d out of bounds (len %d)", idx, len(list))
			}
			idVal = list[idx]
		} else {
			// Object-based item
			obj, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("array element is not an object (got %T), cannot use field '%s'", item, indexField)
			}
			var found bool
			idVal, found = obj[indexField]
			if !found {
				return nil, fmt.Errorf("index field '%s' not found in element", indexField)
			}
		}

		// Convert idVal to string for map key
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

func isIgnored(path string, ignorePaths []string) bool {
	if len(ignorePaths) == 0 {
		return false
	}

	normalized := normalizePath(path)

	for _, pattern := range ignorePaths {
		if strings.Contains(pattern, "*") {
			if matchWildcard(pattern, path) {
				return true
			}
		} else {
			if path == pattern || normalized == pattern {
				return true
			}
		}
	}
	return false
}
