package engine

import "api-comparison/internal/model"

// GeneratePermutations generates all combinations of parameter values.
func GeneratePermutations(params []model.Param) []map[string]string {
	if len(params) == 0 {
		return []map[string]string{{}}
	}

	// Start with the first parameter's enums
	var combinations []map[string]string
	firstParam := params[0]

	// If a parameter has no enums, treat it as a single empty value (or skip? Requirement implies enums are provided)
	// Assuming enums are provided. If not, maybe use a placeholder or empty string.
	enums := firstParam.Enums
	if len(enums) == 0 {
		enums = []string{""}
	}

	for _, val := range enums {
		combinations = append(combinations, map[string]string{
			firstParam.Name: val,
		})
	}

	// Iteratively add subsequent parameters
	for i := 1; i < len(params); i++ {
		currentParam := params[i]
		currentEnums := currentParam.Enums
		// Check for empty enums
		if len(currentEnums) == 0 {
			// If a parameter has no enums, it should be treated as having a single empty value
			// to allow other parameters to be permuted.
			currentEnums = []string{""}
		}

		var newCombinations []map[string]string
		for _, existingCombo := range combinations {
			for _, val := range currentEnums {
				// Create a copy of the existing map
				newCombo := make(map[string]string)
				for k, v := range existingCombo {
					newCombo[k] = v
				}
				newCombo[currentParam.Name] = val
				newCombinations = append(newCombinations, newCombo)
			}
		}
		combinations = newCombinations
	}

	return combinations
}
