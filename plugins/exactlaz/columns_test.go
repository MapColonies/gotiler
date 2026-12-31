package exactlaz

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mfbonfigli/gotiler/v3/tiler/model"
	"github.com/mfbonfigli/gotiler/v3/tiler/pointcloud"
)

func TestColumnsFitWebGLAndKeepEveryPart(t *testing.T) {
	var summaries []model.AttributeSummary
	var want []string
	add := func(name string, typ model.AttributeType, words int) {
		s := model.AttributeSummary{}
		s.Name, s.Type = name, typ
		summaries = append(summaries, s)
		for w := range words {
			part := strings.ToUpper(name)
			if words > 1 {
				part = fmt.Sprintf("%s_W%d", part, w)
			}
			want = append(want, part)
		}
	}
	add("intensity", model.AttributeUint16, 1)
	add("classification", model.AttributeUint8, 1)
	add("gps_time", model.AttributeFloat64, 4)
	for i := range 8 {
		add(fmt.Sprintf("small%d", i), model.AttributeUint8, 1)
		add(fmt.Sprintf("wide%d", i), model.AttributeUint32, 2)
	}
	entries, _ := model.AttributeLayout(summaries)
	cols := outputColumns(entries, summaries, false)
	if len(cols) > maxColumns {
		t.Errorf("%d columns", len(cols))
	}
	var got, names []string
	for _, c := range cols {
		got, names = append(got, c.parts...), append(names, c.name())
		if len(c.parts) != len(c.offsets) || len(c.parts) > 4 {
			t.Errorf("%s has %d values", c.name(), len(c.offsets))
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got the parts %v, want %v", got, want)
	}
	if !slices.Contains(names, "INTENSITY") || !slices.Contains(names, "CLASSIFICATION") {
		t.Errorf("the fields used for styling were joined: %v", names)
	}
}

// Draco gives back value = integer * (range / most) with 32-bit floats.
func TestPositionStepSurvivesDraco(t *testing.T) {
	step := pointcloud.LasGrid{Scale: [3]float64{0.000135, 1, 1}}.PositionStep()
	for shift := range 7 {
		drawn := step * float64(int(1)<<shift)
		for bits := 1; bits <= 16; bits++ {
			most := 1<<bits - 1
			delta := float32(float64(most)*drawn) / float32(most)
			for i := range most + 1 {
				if got := float32(i) * delta; float64(got) != float64(i)*drawn {
					t.Fatalf("step %d of %d becomes %v, want %v", i, most, got, float64(i)*drawn)
				}
			}
		}
	}
}
