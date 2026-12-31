package writer

import (
	"fmt"
	"math"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/mfbonfigli/gotiler/v3/internal/tileset"
	"github.com/mfbonfigli/gotiler/v3/tiler/coord"
	"github.com/mfbonfigli/gotiler/v3/tiler/model"
	"github.com/mfbonfigli/gotiler/v3/tiler/plugin"
	"github.com/mfbonfigli/gotiler/v3/tiler/pointcloud"
	"github.com/mfbonfigli/gotiler/v3/tiler/tree"
)

// exactPlacer builds the tileset of a plugin.LasGridEncoder, whose files each
// have a transform from the grid of the LAS file to the earth.
type exactPlacer struct {
	grid       pointcloud.LasGrid
	converter  coord.Converter
	extensions []string
	gltf       bool
	mu         sync.Mutex
	pieces     map[string][]plugin.TilePiece
	correction float64
}

// WithLasGrid sets the grid of the input for encoders that keep it, and the
// converter used to place the tiles.
func WithLasGrid(grid pointcloud.LasGrid, converter coord.Converter) func(*StandardWriter) {
	return func(w *StandardWriter) {
		w.exact = &exactPlacer{grid: grid, converter: converter, pieces: map[string][]plugin.TilePiece{}}
	}
}

func (x *exactPlacer) project(flatCoords []float64) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.converter.ToWGS84CartesianFlat(x.grid.CRS, flatCoords)
}

func (x *exactPlacer) add(prefix string, pieces []plugin.TilePiece) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.pieces[prefix] = pieces
}

// frame is an affine placement in EPSG:4978: the rows of its matrix.
type frame [3][4]float64

// under returns the transform of a tile placed by f in a tile placed by
// parent, in column-major order, or nil when they are the same.
func (f frame) under(parent *frame) *[16]float64 {
	m := f
	if parent != nil {
		if *parent == f {
			return nil
		}
		p := *parent
		var inv [3][3]float64
		det := 0.0
		for i := range 3 {
			for j := range 3 {
				a, b, c, d := (j+1)%3, (j+2)%3, (i+1)%3, (i+2)%3
				inv[i][j] = p[a][c]*p[b][d] - p[a][d]*p[b][c]
			}
			det += p[0][i] * inv[i][0]
		}
		shifted := f
		for r := range 3 {
			shifted[r][3] -= p[r][3]
		}
		for r := range 3 {
			for c := range 4 {
				m[r][c] = (inv[r][0]*shifted[0][c] + inv[r][1]*shifted[1][c] + inv[r][2]*shifted[2][c]) / det
			}
		}
	}
	return &[16]float64{
		m[0][0], m[1][0], m[2][0], 0, m[0][1], m[1][1], m[2][1], 0,
		m[0][2], m[1][2], m[2][2], 0, m[0][3], m[1][3], m[2][3], 1,
	}
}

func (f frame) unit(axis int) float64 {
	return math.Sqrt(f[0][axis]*f[0][axis] + f[1][axis]*f[1][axis] + f[2][axis]*f[2][axis])
}

type gridBox struct{ min, max [3]int32 }

func (b gridBox) with(o gridBox) gridBox {
	for a := range 3 {
		b.min[a], b.max[a] = min(b.min[a], o.min[a]), max(b.max[a], o.max[a])
	}
	return b
}

// boxPadding is added to the boxes, in meters: tiles that overlap are drawn
// with slightly different matrices.
const boxPadding = 0.05

// pieceTile returns the tile of one file, whose box also holds all of box.
func (x *exactPlacer) pieceTile(p plugin.TilePiece, box gridBox, parent *frame) *tileset.Tile {
	f := frame(p.ToECEF)
	t := &tileset.Tile{
		Refine:    string(model.RefineAdd),
		Transform: f.under(parent),
		Content:   path.Join(dataFolder, p.Content),
		Metadata:  TilesetMetadata{Class: "tile", Properties: map[string]any{"LAZ_ORIGIN": p.Min}},
	}
	for a := range 3 {
		lo := float64(int64(box.min[a])-int64(p.Min[a])) * x.grid.PositionStep()
		hi := float64(int64(box.max[a])-int64(p.Min[a])) * x.grid.PositionStep()
		t.Box[a] = (lo + hi) / 2
		t.Box[3+4*a] = (hi-lo)/2 + boxPadding/f.unit(a)
	}
	return t
}

// build returns the tile of node, placed by a frame in its parent's frame, and
// the grid box of the points of the subtree. parentError is in meters.
func (x *exactPlacer) build(node tree.Node, prefix string, local frame, parent *frame, parentError float64) (*tileset.Tile, gridBox, error) {
	pieces := x.pieces[prefix]
	if len(pieces) == 0 {
		return x.emptyTile(node, prefix, local, parent)
	}
	box := gridBox{pieces[0].Min, pieces[0].Max}
	for _, p := range pieces {
		box = box.with(gridBox{p.Min, p.Max})
	}
	geometricError := node.GeometricError() * x.correction
	own := local
	if len(pieces) == 1 {
		own = frame(pieces[0].ToECEF)
	}
	var children []*tileset.Tile
	for i := range 8 {
		child := node.ChildrenAt(uint8(i))
		if child == nil || child.TotalNumberOfPoints() == 0 {
			continue
		}
		t, b, err := x.build(child, prefix+strconv.Itoa(i), local, &own, geometricError)
		if err != nil {
			return nil, box, err
		}
		children = append(children, t)
		box = box.with(b)
	}
	if len(pieces) == 1 {
		t := x.pieceTile(pieces[0], box, parent)
		// Viewers scale the geometric error with the transform.
		t.GeometricError = geometricError / max(own.unit(0), own.unit(1), own.unit(2))
		t.Children = children
		return t, box, nil
	}
	// The files of a wide node are shown together, by a tile without content
	// that is refined as soon as the node is needed. The children of the node
	// hang from a second one, which has the geometric error of the node.
	b := node.BoundingBox()
	nodeBox := b.AsCesiumBox()
	for _, half := range [3]int{3, 7, 11} {
		nodeBox[half] += boxPadding
	}
	t := &tileset.Tile{Box: nodeBox, Refine: string(model.RefineAdd), Transform: own.under(parent), GeometricError: max(parentError, geometricError)}
	for _, p := range pieces {
		t.Children = append(t.Children, x.pieceTile(p, gridBox{p.Min, p.Max}, &own))
	}
	if len(children) > 0 {
		t.Children = append(t.Children, &tileset.Tile{Box: nodeBox, Refine: string(model.RefineAdd), GeometricError: geometricError, Children: children})
	}
	return t, box, nil
}

// emptyTile returns the tile of a node without points of its own. Its error is
// a third of its size, so its children show until it is tiny on the screen.
func (x *exactPlacer) emptyTile(node tree.Node, prefix string, local frame, parent *frame) (*tileset.Tile, gridBox, error) {
	b := node.BoundingBox()
	size := max(b.Xmax-b.Xmin, b.Ymax-b.Ymin, b.Zmax-b.Zmin)
	t := &tileset.Tile{Box: b.AsCesiumBox(), Refine: string(model.RefineAdd), Transform: local.under(parent), GeometricError: max(size/3, node.GeometricError()*x.correction)}
	for _, half := range [3]int{3, 7, 11} {
		t.Box[half] += boxPadding
	}
	var box gridBox
	for i := range 8 {
		child := node.ChildrenAt(uint8(i))
		if child == nil || child.TotalNumberOfPoints() == 0 {
			continue
		}
		c, b, err := x.build(child, prefix+strconv.Itoa(i), local, &local, t.GeometricError)
		if err != nil {
			return nil, box, err
		}
		if len(t.Children) == 0 {
			box = b
		}
		t.Children, box = append(t.Children, c), box.with(b)
	}
	if len(t.Children) == 0 {
		return nil, box, fmt.Errorf("no content was written for tile %q", prefix)
	}
	return t, box, nil
}

func (x *exactPlacer) writeTileset(w *StandardWriter, t tree.Tree, wp plugin.WriterProvider) error {
	x.correction = w.geCorrection
	node := t.RootNode()
	local := frame{{1, 0, 0, 0}, {0, 1, 0, 0}, {0, 0, 1, 0}}
	if tr := node.ToParentCRS(); tr != nil {
		c := tr.ForwardColumnMajor()
		for r := range 3 {
			for col := range 4 {
				local[r][col] = c[4*col+r]
			}
		}
	}
	root, _, err := x.build(node, "", local, nil, 2*node.GeometricError()*x.correction)
	if err != nil {
		return err
	}
	schema, metadata := x.metadata(t)
	header := tileset.Header{Version: string(w.tilesetVersion), ExtensionsUsed: x.extensions, ExtensionsRequired: x.extensions, Schema: schema}
	if x.gltf {
		if err := writeDraftTileset(wp, root, schema, metadata); err != nil {
			return err
		}
		turnTiles(root, true)
	}
	opts := tileset.Options{MaxTiles: w.maxTilesPerTileset, KeepBoxes: true}
	if _, err := tileset.Write(tileset.Create(wp), root, header, tileset.RootOnly{Metadata: metadata}, opts); err != nil {
		return fmt.Errorf("failed to write the tileset: %w", err)
	}
	return nil
}

// metadata returns what is needed to get the LAS values back: the grid, the
// reference system and the fields with one value for all points.
func (x *exactPlacer) metadata(t tree.Tree) (TilesetSchema, TilesetMetadata) {
	vec3 := TilesetClassProperty{Type: "VEC3", ComponentType: "FLOAT64"}
	number := TilesetClassProperty{Type: "SCALAR", ComponentType: "FLOAT64"}
	props := map[string]TilesetClassProperty{"LAZ_SCALE": vec3, "LAZ_OFFSET": vec3, "POSITION_STEP": number, "LAZ_CRS_WKT": {Type: "STRING"}}
	wkt := x.grid.WKT
	if wkt == "" {
		wkt = x.grid.CRS
	}
	values := map[string]any{"LAZ_SCALE": x.grid.Scale, "LAZ_OFFSET": x.grid.Offset, "POSITION_STEP": x.grid.PositionStep(), "LAZ_CRS_WKT": wkt}
	for _, f := range x.grid.Fields {
		name := strings.ToUpper(f.Name)
		if f.Scaled {
			props["FIELD_SCALE_"+name], values["FIELD_SCALE_"+name] = number, f.Scale
			props["FIELD_OFFSET_"+name], values["FIELD_OFFSET_"+name] = number, f.Offset
		}
		if f.Original != "" {
			props["FIELD_NAME_"+name], values["FIELD_NAME_"+name] = TilesetClassProperty{Type: "STRING"}, f.Original
		}
	}
	if p, ok := t.(tree.AttributeSummaryProvider); ok {
		for _, s := range p.AttributeSummaries() {
			if plugin.StoredOnce(s) {
				name, prop, value := onceStored(s)
				props[name], values[name] = prop, value
			}
		}
	}
	integers := "LAZ coordinate = (LAZ_ORIGIN of the tile + round(POSITION / POSITION_STEP) + POSITION_LOW) * LAZ_SCALE + LAZ_OFFSET. POSITION_LOW is 0 in tiles without it. Properties X_W0, X_W1, ... are the 16-bit words of value X, lowest first."
	if x.gltf {
		integers = "LAZ coordinate = (LAZ_ORIGIN of the tile + POSITION + POSITION_LOW) * LAZ_SCALE + LAZ_OFFSET, where POSITION is the whole number in the accessor, before the scale POSITION_STEP of the node. POSITION_LOW is 0 in tiles without it. A property X that is a vector of UINT16 and has no name of its own holds the 16-bit words of one value, lowest first. One with a name A__B__C holds A, B and C, where the 16-bit words of X are X_W0, X_W1, ..."
	}
	return TilesetSchema{ID: "laz", Classes: map[string]TilesetSchemaClass{
		"dataset": {
			Description: integers + " A vector named A__B__C holds A, B and C in its parts. FIELD_NAME_X is the name of X in the LAZ, where it differs. ALL_POINTS_X is the value of X for every point, and ALL_POINTS_BITS_X the bits of that value in hexadecimal.",
			Properties:  props,
		},
		"tile": {Properties: map[string]TilesetClassProperty{"LAZ_ORIGIN": {Type: "VEC3", ComponentType: "INT32", Required: true}}},
	}}, TilesetMetadata{Class: "dataset", Properties: values}
}

// onceStored returns the metadata property of a field with one value. Values
// that may change as a JSON number are written as their bits.
func onceStored(s model.AttributeSummary) (string, TilesetClassProperty, any) {
	name := strings.ToUpper(s.Name)
	number := TilesetClassProperty{Type: "SCALAR", ComponentType: "FLOAT64"}
	if v, ok := s.Min.(float32); ok {
		s.Min = float64(v) // the same value, with all its digits
	}
	if v, ok := s.Min.(float64); ok {
		if !math.IsNaN(v) && !math.IsInf(v, 0) && (v != 0 || !math.Signbit(v)) {
			return "ALL_POINTS_" + name, number, v
		}
	} else if s.Min != nil && len(s.First) <= 4 {
		return "ALL_POINTS_" + name, number, s.Min
	}
	bits := make([]byte, len(s.First))
	for i, b := range s.First {
		bits[len(bits)-1-i] = b
	}
	return "ALL_POINTS_BITS_" + name, TilesetClassProperty{Type: "STRING"}, fmt.Sprintf("%x", bits)
}
