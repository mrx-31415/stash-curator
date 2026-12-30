package main

// Plain float helpers replacing the bit-exact CPython ports: stored outputs
// are compared with tolerance now, so stdlib math suffices.

// sumFloats is a plain left-to-right accumulation.
func sumFloats(values []float64) float64 {
	total := 0.0
	for _, value := range values {
		total += value
	}
	return total
}

// sumByName and sumSquaresByName add a map's values in name order. Go walks a
// map in a random order and a sum of floats depends on the order, so anything
// else gives a slightly different result every time.
func sumByName(values map[string]float64) float64 {
	total := 0.0
	for _, name := range sortedStringKeys(values) {
		total += values[name]
	}
	return total
}

func sumSquaresByName(values map[string]float64) float64 {
	total := 0.0
	for _, name := range sortedStringKeys(values) {
		total += values[name] * values[name]
	}
	return total
}
