package main

import (
	"math"
	"testing"
)

// Performer values combine as a mean of the liked ones (plus damped dislikes),
// so extra performers are not extra chances to match. Mirrors the Python test.
func TestAsymmetricDoesNotRewardMorePerformers(t *testing.T) {
	cases := []struct {
		values []float64
		want   float64
	}{
		{[]float64{0.4}, 0.4},
		{[]float64{0.4, 0.1}, 0.25},
		{[]float64{0.4, 0}, 0.4},
		{[]float64{0.4, -0.2}, 0.35},
		{nil, 0},
	}
	for _, c := range cases {
		if got := asymmetric(c.values); math.Abs(got-c.want) > 1e-12 {
			t.Errorf("asymmetric(%v) = %v, want %v", c.values, got, c.want)
		}
	}
}
