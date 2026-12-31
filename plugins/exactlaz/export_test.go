package exactlaz

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/mfbonfigli/gotiler/v3/internal/meshopttest"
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
		for c, part := range strings.Split(name, "__") {
			field, word := fieldAndWord(part)
			for i := range points {
				points[i].Fields[field] |= int64(values[i*size+c]) << (16 * word)
			}
		}
	}
	return points
}

func fieldAndWord(part string) (string, int) {
	word := 0
	if i := strings.LastIndex(part, "_W"); i >= 0 {
		if _, err := fmt.Sscanf(part[i:], "_W%d", &word); err == nil {
			return part[:i], word
		}
	}
	return part, 0
}

// DecodeGLBForTest decodes a tile written by writeGLB. The positions are scaled
// as by its node.
func DecodeGLBForTest(t *testing.T, b []byte) []TestPoint {
	t.Helper()
	size := int(binary.LittleEndian.Uint32(b[12:]))
	if string(b[:4]) != "glTF" || int(binary.LittleEndian.Uint32(b[8:])) != len(b) || len(b)%4 != 0 {
		t.Fatal("not a valid .glb header")
	}
	var g struct {
		Extensions struct {
			Metadata struct {
				Schema struct {
					Classes struct {
						Point struct {
							Properties map[string]struct{ Name string }
						}
					}
				}
			} `json:"EXT_structural_metadata"`
		}
		Nodes  []struct{ Scale [3]float64 }
		Meshes []struct {
			Primitives []struct{ Attributes map[string]int }
		}
		Accessors []struct {
			BufferView, ComponentType, Count int
			Type                             string
		}
		BufferViews []struct {
			Extensions map[string]struct {
				ByteOffset, ByteLength, ByteStride int
				Filter                             string
			}
		}
	}
	if err := json.Unmarshal(b[20:20+size], &g); err != nil {
		t.Fatal(err)
	}
	body := b[28+size:]
	attributes := g.Meshes[0].Primitives[0].Attributes
	points := make([]TestPoint, g.Accessors[attributes["POSITION"]].Count)
	for i := range points {
		points[i].Fields = map[string]int64{}
	}
	if len(attributes) > maxColumns+2 {
		t.Errorf("the tile has %d attributes", len(attributes))
	}
	for name, id := range attributes {
		a := g.Accessors[id]
		v := g.BufferViews[a.BufferView].Extensions[meshoptExtension]
		data, err := meshopttest.DecodeStream(body[v.ByteOffset:v.ByteOffset+v.ByteLength], a.Count, v.ByteStride)
		if err != nil {
			t.Fatal(err)
		}
		n := 1
		if a.Type != "SCALAR" {
			n = int(a.Type[3] - '0')
		}
		value := func(point, c int) int64 {
			at := data[point*v.ByteStride:]
			switch a.ComponentType {
			case 5120:
				return int64(int8(at[c]))
			case 5121:
				return int64(at[c])
			case 5122:
				return int64(int16(binary.LittleEndian.Uint16(at[2*c:])))
			case 5123:
				return int64(binary.LittleEndian.Uint16(at[2*c:]))
			}
			bits := binary.LittleEndian.Uint32(at[4*c:])
			if v.Filter != "EXPONENTIAL" || bits>>24 > 10 || bits>>23&1 != 0 {
				t.Fatalf("%s is not stored as whole numbers", name)
			}
			return int64(bits&(1<<23-1)) << (bits >> 24)
		}
		if name == "POSITION" {
			for i := range points {
				for c := range 3 {
					points[i].Position[c] = float32(float64(value(i, c)) * g.Nodes[0].Scale[c])
				}
			}
			continue
		}
		if name == "_"+positionLow {
			for i := range points {
				for c := range 3 {
					points[i].Low[c] = value(i, c)
				}
			}
			continue
		}
		if strings.Contains(name, "__") {
			t.Errorf("the attribute name %s is not allowed in shaders", name)
		}
		id := name[1:]
		if joined := g.Extensions.Metadata.Schema.Classes.Point.Properties[id].Name; joined != "" {
			id = joined
		}
		parts := strings.Split(id, "__")
		for c := range n {
			field, word := parts[0], c // a vector of the words of one field
			if len(parts) == n {
				field, word = fieldAndWord(parts[c])
			}
			for i := range points {
				points[i].Fields[field] |= value(i, c) << (16 * word)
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
