package engine

import "api-comparison/internal/model"

// CountPermutations calculates the total number of combinations without generating them.
func CountPermutations(params []model.Param) int64 {
	if len(params) == 0 {
		return 1
	}
	var count int64 = 1
	for _, p := range params {
		l := int64(len(p.Enums))
		if l == 0 {
			l = 1
		}
		count *= l
	}
	return count
}

// PermutationGenerator creates an iterator for parameter combinations.
// This is more memory efficient than generating all permutations at once.
func PermutationGenerator(params []model.Param) <-chan map[string]string {
	ch := make(chan map[string]string)

	go func() {
		defer close(ch)
		if len(params) == 0 {
			ch <- map[string]string{}
			return
		}

		// Helper for recursive generation
		var generate func(index int, current map[string]string)
		generate = func(index int, current map[string]string) {
			if index == len(params) {
				// Deep copy the map before sending
				result := make(map[string]string, len(current))
				for k, v := range current {
					result[k] = v
				}
				ch <- result
				return
			}

			p := params[index]
			enums := p.Enums
			if len(enums) == 0 {
				enums = []string{""}
			}

			for _, val := range enums {
				current[p.Name] = val
				generate(index+1, current)
			}
		}

		generate(0, make(map[string]string, len(params)))
	}()

	return ch
}

// GeneratePermutations is kept for compatibility but uses the generator.
func GeneratePermutations(params []model.Param) []map[string]string {
	var results []map[string]string
	for p := range PermutationGenerator(params) {
		results = append(results, p)
	}
	return results
}
