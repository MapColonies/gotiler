package exactlaz_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mfbonfigli/golaz"
	"github.com/mfbonfigli/gotiler/v3/plugins/exactlaz"
	"github.com/mfbonfigli/gotiler/v3/tiler"
)

type tileJSON struct {
	Transform *[16]float64
	Metadata  struct {
		Properties struct {
			Origin [3]int64 `json:"LAZ_ORIGIN"`
		}
	}
	Content  struct{ URI string }
	Children []tileJSON
}

type fileJSON struct {
	Root     tileJSON
	Schema   json.RawMessage
	Metadata struct{ Properties map[string]any }
}

func multiply(a, b [16]float64) (m [16]float64) {
	for c := range 4 {
		for r := range 4 {
			for k := range 4 {
				m[4*c+r] += a[4*k+r] * b[4*c+k]
			}
		}
	}
	return m
}

// readBack returns a line per point with every field, and the position drawn.
func readBack(t *testing.T, dir string) (lines []string, meta map[string]any, drawn map[string][3]float64) {
	t.Helper()
	drawn = map[string][3]float64{}
	var step float64
	load := func(name string) fileJSON {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		var f fileJSON
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		if f.Schema == nil {
			t.Errorf("%s has tiles with metadata but no schema", name)
		}
		return f
	}
	var walk func(tile tileJSON, folder string, m [16]float64)
	walk = func(tile tileJSON, folder string, m [16]float64) {
		if tile.Transform != nil {
			m = multiply(m, *tile.Transform)
		}
		if uri := tile.Content.URI; uri != "" {
			name := path.Join(folder, uri)
			if strings.HasSuffix(uri, ".json") {
				walk(load(name).Root, path.Dir(name), m)
			} else {
				b, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range exactlaz.DecodeForTest(t, b) {
					var at [3]float64
					for a := range 3 {
						at[a] = m[a]*float64(p.Position[0]) + m[4+a]*float64(p.Position[1]) + m[8+a]*float64(p.Position[2]) + m[12+a]
						p.Fields[string("XYZ"[a])] = tile.Metadata.Properties.Origin[a] + p.Low[a] + int64(math.Round(float64(p.Position[a])/step))
					}
					line := fmt.Sprint(p.Fields)
					lines = append(lines, line)
					drawn[fmt.Sprint(p.Fields["X"], p.Fields["Y"], p.Fields["Z"])] = at
				}
			}
		}
		for _, c := range tile.Children {
			walk(c, folder, m)
		}
	}
	root := load("tileset.json")
	meta = root.Metadata.Properties
	step = meta["POSITION_STEP"].(float64)
	walk(root.Root, "", [16]float64{0: 1, 5: 1, 10: 1, 15: 1})
	slices.Sort(lines)
	return lines, meta, drawn
}

// writeLAZ writes n points spread over size meters, with random fields.
func writeLAZ(t *testing.T, name string, n int, size float64, scale [3]float64) (lines []string) {
	t.Helper()
	h := golaz.WriterHeader{PointFormat: 3, ScaleX: scale[0], ScaleY: scale[1], ScaleZ: scale[2], OffsetX: 500000, OffsetY: 4500000}
	w, err := golaz.Create(name, h)
	if err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewSource(1))
	for i := range n {
		p := golaz.NewPoint(3)
		p.X, p.Y, p.Z = 500000+r.Float64()*size, 4500000+r.Float64()*size, r.Float64()*100
		p.RawX, p.RawY, p.RawZ = int32(math.Round((p.X-500000)/scale[0])), int32(math.Round((p.Y-4500000)/scale[1])), int32(math.Round(p.Z/scale[2]))
		p.X, p.Y, p.Z = float64(p.RawX)*scale[0]+500000, float64(p.RawY)*scale[1]+4500000, float64(p.RawZ)*scale[2]
		p.Intensity, p.PointSourceID, p.UserData = uint16(r.Uint32()), 7, uint8(i%2)
		p.ReturnNumber, p.NumberOfReturns = 1, 2
		p.Classification, p.ClassificationFlags = uint8(i%32), uint8(r.Intn(8)) // withheld points must stay
		p.ScanAngleDegrees = float64(r.Intn(181) - 90)
		bits := math.Float64bits(1e8 + r.Float64()*1e6)
		p.SetGPSTime(math.Float64frombits(bits))
		red, green, blue := uint16(r.Uint32()), uint16(r.Uint32()), uint16(r.Uint32())
		p.SetRGB(red, green, blue)
		if err := w.WritePoint(p); err != nil {
			t.Fatal(err)
		}
		flags := p.ClassificationFlags
		lines = append(lines, fmt.Sprint(map[string]int64{
			"X": int64(p.RawX), "Y": int64(p.RawY), "Z": int64(p.RawZ), "INTENSITY": int64(p.Intensity), "USER_DATA": int64(p.UserData),
			"CLASSIFICATION": int64(p.Classification), "SYNTHETIC": int64(flags & 1), "KEY_POINT": int64(flags >> 1 & 1), "WITHHELD": int64(flags >> 2 & 1),
			"SCAN_ANGLE": int64(p.ScanAngleDegrees), "GPS_TIME": int64(bits), "RED": int64(red), "GREEN": int64(green), "BLUE": int64(blue),
		}))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(lines)
	return lines
}

func convert(t *testing.T, name, crs string, options ...func(*tiler.TilerOptions)) (string, error) {
	t.Helper()
	gt, err := tiler.NewGoTiler()
	if err != nil {
		t.Fatal(err)
	}
	opts := tiler.NewTilerOptions(tiler.WithEncoder(exactlaz.EncoderExactPNTS), tiler.WithAttributes(exactlaz.Attributes()),
		tiler.WithPointsPerTile(1000), tiler.WithParentPoints(exactlaz.ParentPoints(1000)), tiler.WithParentSize(exactlaz.ParentSize), tiler.WithMaxTilesPerTileset(20))
	for _, o := range options {
		o(opts)
	}
	out := t.TempDir()
	return out, gt.ProcessFiles([]string{name}, out, crs, opts, context.Background())
}

func TestEveryBitComesBack(t *testing.T) {
	for _, tc := range []struct {
		name  string
		size  float64
		scale [3]float64
	}{
		{"wide", 20000, [3]float64{0.001, 0.001, 0.001}},
		{"different scales", 300, [3]float64{0.01, 0.01, 0.00037}},
		{"very fine", 1000, [3]float64{0.000001, 0.000001, 0.000001}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := filepath.Join(t.TempDir(), "in.laz")
			want := writeLAZ(t, in, 20000, tc.size, tc.scale)
			out, err := convert(t, in, "EPSG:32633")
			if err != nil {
				t.Fatal(err)
			}
			got, meta, drawn := readBack(t, out)
			if !slices.Equal(got, want) {
				t.Fatalf("%d points came back of %d, or their fields differ\n%s\n%s", len(got), len(want), got[0], want[0])
			}
			for k, v := range map[string]float64{"POINT_SOURCE_ID": 7, "RETURN_NUMBER": 1, "NUMBER_OF_RETURNS": 2, "EDGE_OF_FLIGHT_LINE": 0} {
				if meta["ALL_POINTS_"+k] != v {
					t.Errorf("%s is %v in the metadata, want %v", k, meta["ALL_POINTS_"+k], v)
				}
			}
			exactlaz.CheckPlacementForTest(t, "EPSG:32633", tc.scale, [3]float64{500000, 4500000, 0}, drawn)
		})
	}
}

func TestOptionsThatLoseDataAreRefused(t *testing.T) {
	in := filepath.Join(t.TempDir(), "in.laz")
	writeLAZ(t, in, 100, 10, [3]float64{0.01, 0.01, 0.01})
	if _, err := convert(t, in, "EPSG:32633", tiler.WithRefineMode("REPLACE")); err == nil {
		t.Error("refine mode REPLACE repeats points and was accepted")
	}
}
