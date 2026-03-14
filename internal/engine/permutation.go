package engine

import (
	"api-comparison/internal/model"
	"context"
	"sync"
)

var mapPool = sync.Pool{
	New: func() interface{} {
		return make(map[string]string)
	},
}

// RecycleMap returns a map to the pool after clearing it.
// Call this ONLY when you are done with the map.
func RecycleMap(m map[string]string) {
	for k := range m {
		delete(m, k)
	}
	mapPool.Put(m)
}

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
// Uses context to prevent goroutine leaks on cancellation.
func PermutationGenerator(ctx context.Context, params []model.Param) <-chan map[string]string {
	ch := make(chan map[string]string)

	go func() {
		defer close(ch)
		if len(params) == 0 {
			select {
			case ch <- map[string]string{}:
			case <-ctx.Done():
			}
			return
		}

		var generate func(index int, current map[string]string) bool
		generate = func(index int, current map[string]string) bool {
			if index == len(params) {
				// Use pool for result map
				result := mapPool.Get().(map[string]string)
				for k, v := range current {
					result[k] = v
				}
				select {
				case ch <- result:
					return true
				case <-ctx.Done():
					RecycleMap(result) // Clean up if context done before send
					return false
				}
			}

			p := params[index]
			enums := p.Enums
			if len(enums) == 0 {
				enums = []string{""}
			}

			for _, val := range enums {
				current[p.Name] = val
				if !generate(index+1, current) {
					return false
				}
			}
			return true
		}

		generate(0, make(map[string]string, len(params)))
	}()

	return ch
}
