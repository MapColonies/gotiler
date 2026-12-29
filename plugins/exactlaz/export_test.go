package exactlaz

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/mfbonfigli/gotiler/v3/tiler/coord/proj"
)

type TestPoint struct {
	Position [3]float32
	Low      [3]int64
	Fields   map[string]int64
}

// DecodeForTest decodes a .pnts file and joins the 16-bit words of its fields.
func DecodeForTest(t *testing.T, b []byte) []TestPoint {
	t.Helper()
	u32 := func(at int) int { return int(binary.LittleEndian.Uint32(b[at:])) }
	if string(b[:4]) != "pnts" || u32(8) != len(b) || len(b)%8 != 0 {
		t.Fatal("not a valid .pnts header")
	}
	var feature struct {
		N          int `json:"POINTS_LENGTH"`
		Extensions map[string]struct{ ByteLength int }
	}
	var batch struct {
		Extensions map[string]struct{ Properties map[string]int }
	}
	var columns map[string]struct{ Type string }
	body := 28 + u32(12)
	if err := json.Unmarshal(b[28:body], &feature); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b[body+u32(16):], &batch); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b[body+u32(16):], &columns); err != nil {
		t.Fatal(err)
	}
	if len(columns)-1 > maxColumns+1 {
		t.Errorf("the tile has %d columns", len(columns)-1)
	}
	data := b[body : body+feature.Extensions[dracoExtension].ByteLength]
	positions, err := decodeDracoPositions(data, feature.N)
	if err != nil {
		t.Fatal(err)
	}
	points := make([]TestPoint, feature.N)
	for i := range points {
		points[i] = TestPoint{Position: [3]float32(positions[3*i:]), Fields: map[string]int64{}}
	}
	for name, id := range batch.Extensions[dracoExtension].Properties {
		size := 1
		if s := columns[name].Type; s != "SCALAR" {
			size = int(s[3] - '0')
		}
		values, err := decodeDracoColumn(data, feature.N, size, id)
		if err != nil {
			t.Fatal(err)
		}
		if name == positionLow {
			for i, v := range values {
				points[i/3].Low[i%3] = int64(v)
			}
			continue
		}
		parts := strings.Split(name, "__")
		for c, part := range parts {
			shift := 0
			if i := strings.LastIndex(part, "_W"); i >= 0 {
				if _, err := fmt.Sscanf(part[i:], "_W%d", &shift); err == nil {
					part = part[:i]
				}
			}
			for i := range points {
				points[i].Fields[part] |= int64(values[i*size+c]) << (16 * shift)
			}
		}
	}
	return points
}

// CheckPlacementForTest compares where points are drawn with where they are.
func CheckPlacementForTest(t *testing.T, crs string, scale, offset [3]float64, drawn map[string][3]float64) {
	t.Helper()
	c, err := proj.NewConverter()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Cleanup()
	var worst float64
	for key, at := range drawn {
		var q [3]float64
		if _, err := fmt.Sscan(key, &q[0], &q[1], &q[2]); err != nil {
			t.Fatal(err)
		}
		for a := range q {
			q[a] = q[a]*scale[a] + offset[a]
		}
		if err := c.ToWGS84CartesianFlat(crs, q[:]); err != nil {
			t.Fatal(err)
		}
		worst = max(worst, math.Hypot(math.Hypot(q[0]-at[0], q[1]-at[1]), q[2]-at[2]))
	}
	if worst > 1.5*maxPlacementError {
		t.Errorf("a point is drawn %.3f m from its place", worst)
	}
}
