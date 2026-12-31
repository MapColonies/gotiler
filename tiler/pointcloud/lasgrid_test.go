package pointcloud

import (
	"math"
	"testing"
)

func TestPositionStep(t *testing.T) {
	for _, scale := range []float64{1e-7, 1e-6, 1e-5, 0.0001, 0.00025, 0.001, 0.01, 0.5, 1} {
		step := LasGrid{Scale: [3]float64{scale, scale / 10, scale / 3}}.PositionStep()
		if fraction, _ := math.Frexp(step); fraction != 0.5 {
			t.Errorf("the step %v for scale %v is not a power of two", step, scale)
		}
		if r := scale / step; r < 4 || r >= 8 {
			t.Errorf("the step for scale %v is %v times smaller, want 4 to 8", scale, r)
		}
	}
}
