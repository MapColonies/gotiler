// Package exactlaz writes LAS/LAZ files as 3D Tiles without changing a value:
// every point, its integer coordinates and the original bits of every field.
//
// There are two kinds of tiles. EncoderExactPNTS writes .pnts files with
// 3DTILES_draco_point_compression. Positions are quantized on the grid of the
// LAS file, so rounding POSITION / step and adding POSITION_LOW, where a tile
// has it, gives the original integers. Fields wider than 16 bits, such as GPS
// time, are split into 16-bit columns NAME_W0 (lowest) to NAME_W3.
//
// EncoderExactGLB writes glTF files with KHR_meshopt_compression, in which
// POSITION holds the original integers (in tiles of more than 22 bits, with
// POSITION_LOW) and wide fields are vectors of 16-bit
// words. They are larger, but not of a deprecated tile format.
//
// When a file has more fields than WebGL viewers can draw, columns are joined
// into vectors. Fields with one value in the whole data set are stored once, in
// the tileset metadata.
package exactlaz

import (
	"cmp"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	mathbits "math/bits"
	"slices"
	"strings"

	"github.com/mfbonfigli/gotiler/v3/tiler/model"
	"github.com/mfbonfigli/gotiler/v3/tiler/plugin"
	"github.com/mfbonfigli/gotiler/v3/tiler/pointcloud"
	"github.com/mfbonfigli/gotiler/v3/tiler/tree"
	"github.com/mfbonfigli/gotiler/v3/version"
)

const (
	// EncoderExactPNTS is the ID of the encoder of .pnts tiles with Draco.
	EncoderExactPNTS = "pnts-exact"
	// EncoderExactGLB is the ID of the encoder of glTF tiles with meshopt.
	EncoderExactGLB = "glb-exact"

	dracoExtension = "3DTILES_draco_point_compression"

	// maxPlacementError is the largest distance in meters between where a point
	// is drawn and where it is. The matrix of a file is flat and the earth is
	// not, and POSITION has drawnBits, so wide nodes are split until they are
	// within it.
	// It only concerns drawing: the stored coordinates are exact.
	maxPlacementError = 0.02

	// ParentSize is the largest side in meters of tiles that take points from
	// the tiles below them. Tiles are split at about this size to be within
	// maxPlacementError, so wider ones would be many files with few points
	// each, and a view from far away would need a request for each.
	ParentSize = 1000

	// drawnBits is the most bits of POSITION. CesiumJS reads quantized .pnts
	// positions as 16-bit integers and draws points with more in wrong places.
	// The low bits of wider tiles are in the column positionLow.
	drawnBits   = 16
	positionLow = "POSITION_LOW"

	// drawnBitsGLB is the same for glTF tiles, whose positions can be floats.
	drawnBitsGLB = 22
)

func init() {
	plugin.RegisterGeometryEncoder(EncoderExactPNTS, func(model.Attributes) plugin.GeometryEncoder { return &Encoder{} })
	plugin.RegisterGeometryEncoder(EncoderExactGLB, func(model.Attributes) plugin.GeometryEncoder { return &Encoder{glb: true} })
}

// Attributes returns the attribute selection the encoder needs.
func Attributes() model.Attributes { return model.NewAttributes(pointcloud.AttrLasRecord) }

// ParentPoints returns how many points a tile should take from the tiles below
// it. The default of half their points leaves gaps along the scan lines of the
// detailed tiles, which then take about 20% more space.
func ParentPoints(pointsPerTile int) int { return max(2, pointsPerTile*2/5) }

// Encoder implements plugin.LasGridEncoder.
type Encoder struct {
	grid    pointcloud.LasGrid
	project plugin.Projection
	glb     bool // glTF tiles instead of .pnts
}

func (e *Encoder) TilesetVersion() version.TilesetVersion { return version.TilesetVersion_1_1 }
func (e *Encoder) ContentFilename() string                { return "d" + e.suffix() }
func (e *Encoder) GLTFContent() bool                      { return e.glb }

func (e *Encoder) TilesetExtensions() []string {
	if e.glb {
		return nil // 3D Tiles 1.1 includes glTF tiles
	}
	return []string{dracoExtension}
}

func (e *Encoder) suffix() string {
	if e.glb {
		return ".glb"
	}
	return ".pnts"
}

func (e *Encoder) UseLasGrid(grid pointcloud.LasGrid, project plugin.Projection) {
	e.grid, e.project = grid, project
}

func (e *Encoder) Write(n tree.Node, wp plugin.WriterProvider, prefix string) error {
	_, err := e.WritePieces(n, wp, prefix)
	return err
}

// maxColumns is how many attributes a tile has at most next to POSITION:
// WebGL viewers cannot draw points with more than 16 in all, CesiumJS adds a
// color of its own, and wide tiles have the column positionLow.
const maxColumns = 13

// column is one attribute of the output tiles: one or more values of the same
// type, each at most 16 bits of a field.
type column struct {
	parts   []string // the field, or the word of a field, of each value
	typ     columnType
	size    int   // bytes of one value
	offsets []int // of the values in the packed values of a point
}

func outputColumns(entries []model.AttributeLayoutEntry, summaries []model.AttributeSummary, joinWords bool) []column {
	var groups [][]column // the columns of each field
	total := 0
	for _, en := range entries {
		if isCoordinate(en.Name) || plugin.StoredOnce(summaries[en.SourceIndex]) {
			continue
		}
		name := strings.ToUpper(en.Name)
		var cols []column
		switch en.Type {
		case model.AttributeUint8, model.AttributeBool:
			cols = []column{{[]string{name}, columnUint8, 1, []int{en.Offset}}}
		case model.AttributeInt8:
			cols = []column{{[]string{name}, columnInt8, 1, []int{en.Offset}}}
		case model.AttributeInt16:
			cols = []column{{[]string{name}, columnInt16, 2, []int{en.Offset}}}
		case model.AttributeUint16:
			cols = []column{{[]string{name}, columnUint16, 2, []int{en.Offset}}}
		default:
			for w := 0; w < en.Size/2; w++ {
				cols = append(cols, column{[]string{fmt.Sprintf("%s_W%d", name, w)}, columnUint16, 2, []int{en.Offset + 2*w}})
			}
		}
		groups = append(groups, cols)
		total += len(cols)
	}
	// Separate Draco columns compress best, so values are only joined in vectors
	// when there are too many: first the words of the widest fields.
	for words := 4; words >= 2; words -= 2 {
		for i, g := range groups {
			if (joinWords || total > maxColumns) && len(g) == words {
				joined := g[0]
				for _, c := range g[1:] {
					joined.parts = append(joined.parts, c.parts...)
					joined.offsets = append(joined.offsets, c.offsets...)
				}
				groups[i] = []column{joined}
				total -= words - 1
			}
		}
	}
	cols := slices.Concat(groups...)
	// Then other fields of the same type, up to four at a time. Intensity and
	// classification stay by themselves as long as possible: viewers style
	// points by them.
	for total > maxColumns {
		a, b := -1, -1
		for i := len(cols) - 1; i >= 0 && b < 0; i-- {
			for k := i - 1; k >= 0; k-- {
				if cols[i].typ == cols[k].typ && len(cols[i].offsets)+len(cols[k].offsets) <= 4 && !styled(cols[i].parts[0]) && !styled(cols[k].parts[0]) {
					a, b = k, i
					break
				}
			}
		}
		if b < 0 {
			break // too many for WebGL viewers, but the data stays complete
		}
		cols[a].parts = append(cols[a].parts, cols[b].parts...)
		cols[a].offsets = append(cols[a].offsets, cols[b].offsets...)
		cols = slices.Delete(cols, b, b+1)
		total--
	}
	return cols
}

// name is the property name of the column: the names of its parts joined by two
// underscores, which field names never have.
func (c column) name() string { return strings.Join(c.parts, "__") }

// gltfName is the name of the column in glTF tiles: that of the field when the
// column holds all words of one field, and name otherwise.
func (c column) gltfName() string {
	field, ok := strings.CutSuffix(c.parts[0], "_W0")
	if !ok || len(c.parts) == 1 {
		return c.name()
	}
	for w, part := range c.parts {
		if part != fmt.Sprintf("%s_W%d", field, w) {
			return c.name()
		}
	}
	return field
}

func (c column) vector() string {
	return [...]string{"SCALAR", "VEC2", "VEC3", "VEC4"}[len(c.offsets)-1]
}

func styled(name string) bool { return name == "INTENSITY" || name == "CLASSIFICATION" }

// isCoordinate reports whether the attribute is one of the integer coordinates.
func isCoordinate(name string) bool {
	return name == pointcloud.AttrLasX || name == pointcloud.AttrLasY || name == pointcloud.AttrLasZ
}

type record struct {
	pos    [3]int32
	values model.AttributeValues
	time   uint64
	second uint32
}

func (e *Encoder) WritePieces(node tree.Node, wp plugin.WriterProvider, prefix string) ([]plugin.TilePiece, error) {
	provider, ok := node.(tree.AttributeSummaryProvider)
	if !ok {
		return nil, fmt.Errorf("the tree does not describe its attributes")
	}
	summaries := provider.AttributeSummaries()
	entries, _ := model.AttributeLayout(summaries)
	coord := [3]int{-1, -1, -1}
	gps, returns := -1, -1
	for _, en := range entries {
		switch en.Name {
		case pointcloud.AttrLasX:
			coord[0] = en.Offset
		case pointcloud.AttrLasY:
			coord[1] = en.Offset
		case pointcloud.AttrLasZ:
			coord[2] = en.Offset
		case model.AttrGpsTime:
			if !summaries[en.SourceIndex].Constant {
				gps = en.Offset
			}
		case model.AttrReturnNumber:
			returns = en.Offset
		}
	}
	if min(coord[0], coord[1], coord[2]) < 0 {
		return nil, fmt.Errorf("the points were not read with %s", pointcloud.AttrLasRecord)
	}
	pts, err := node.Points()
	if err != nil {
		return nil, err
	}
	defer pts.Close()
	records := make([]record, pts.Len())
	for i := range records {
		pt, err := pts.Next()
		if err != nil {
			return nil, err
		}
		r := &records[i]
		r.values = pt.Attributes
		for a, off := range coord {
			r.pos[a] = int32(binary.LittleEndian.Uint32(pt.Attributes[off:]))
		}
		if gps >= 0 {
			r.time = orderedBits(binary.LittleEndian.Uint64(pt.Attributes[gps:]))
			if returns >= 0 {
				r.second = uint32(pt.Attributes[returns])
			}
		}
	}
	cols := outputColumns(entries, summaries, e.glb)
	parts, places, err := e.split(records)
	if err != nil {
		return nil, err
	}
	pieces := make([]plugin.TilePiece, len(parts))
	for i, part := range parts {
		name := prefix + e.ContentFilename()
		if i > 0 {
			name = fmt.Sprintf("%sd_%d%s", prefix, i, e.suffix())
		}
		p := &pieces[i]
		p.Content, p.ToECEF = name, places[i]
		p.Min, p.Max = bounds(part)
		sortRecords(part, p.Min, gps >= 0)
		write := e.writePNTS
		if e.glb {
			write = e.writeGLB
		}
		if err := write(part, p.Min, p.Max, cols, wp, name); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	return pieces, nil
}

// orderedBits maps the bits of a float64 to integers in the order of the values.
func orderedBits(b uint64) uint64 {
	if b>>63 != 0 {
		return ^b
	}
	return b | 1<<63
}

func bounds(records []record) (lo, hi [3]int32) {
	lo, hi = records[0].pos, records[0].pos
	for i := range records {
		for a, v := range records[i].pos {
			lo[a], hi[a] = min(lo[a], v), max(hi[a], v)
		}
	}
	return lo, hi
}

// split halves the records until every part can be placed with one matrix.
func (e *Encoder) split(records []record) ([][]record, [][3][4]float64, error) {
	if len(records) == 0 {
		return nil, nil, fmt.Errorf("the tile has no points")
	}
	lo, hi := bounds(records)
	most, axis := 0, -1 // the axis with the most steps, and the one to halve
	for a := range lo {
		if int64(hi[a])-int64(lo[a]) > int64(hi[most])-int64(lo[most]) {
			most = a
		}
	}
	_, shift := e.drawnGrid(lo, hi)
	place, curved, err := e.place(lo, hi)
	divisible := int64(hi[most])-int64(lo[most]) >= 16
	if err != nil && !divisible {
		return nil, nil, err
	}
	var length [3]float64
	longest := 0
	for a := range length {
		length[a] = columnLength(place, a) * e.grid.PositionStep()
		if length[a]*float64(int64(hi[a])-int64(lo[a])) > length[longest]*float64(int64(hi[longest])-int64(lo[longest])) {
			longest = a
		}
	}
	rounded := float64(int64(1)<<shift>>1) * math.Hypot(math.Hypot(length[0], length[1]), length[2])
	if err != nil {
		axis = most // a corner of a very wide box can be outside the reference system
	} else if curved+rounded > maxPlacementError {
		axis = longest
		if rounded > curved {
			axis = most
		}
	}
	// A box of a few steps cannot be halved in a useful way.
	if axis < 0 || int64(hi[axis])-int64(lo[axis]) < 16 {
		return [][]record{records}, [][3][4]float64{place}, nil
	}
	middle := int32((int64(lo[axis]) + int64(hi[axis])) >> 1)
	var low, high []record
	for _, r := range records {
		if r.pos[axis] <= middle {
			low = append(low, r)
		} else {
			high = append(high, r)
		}
	}
	parts, places, err := e.split(low)
	if err != nil {
		return nil, nil, err
	}
	otherParts, otherPlaces, err := e.split(high)
	return append(parts, otherParts...), append(places, otherPlaces...), err
}

// drawnGrid returns the bits of POSITION for the points of a box, and how many
// low bits of the grid positions go in positionLow.
func (e *Encoder) drawnGrid(lo, hi [3]int32) (bits, shift int) {
	most := drawnBits
	if e.glb {
		most = drawnBitsGLB
	}
	largest := uint64(1)
	for a := range lo {
		largest = max(largest, uint64(int64(hi[a])-int64(lo[a])))
	}
	for {
		drawn := (largest + 1<<shift>>1) >> shift
		if bits = mathbits.Len64(drawn); bits <= most {
			return bits, shift
		}
		shift++
	}
}

// lowType is the type of positionLow, which holds shift bits.
func lowType(shift int) columnType {
	if shift > 8 {
		return columnInt16
	}
	return columnInt8
}

func appendLow(b []byte, v int64, shift int) []byte {
	if lowType(shift) == columnInt16 {
		return binary.LittleEndian.AppendUint16(b, uint16(v))
	}
	return append(b, byte(v))
}

func columnLength(m [3][4]float64, c int) float64 {
	return math.Sqrt(m[0][c]*m[0][c] + m[1][c]*m[1][c] + m[2][c]*m[2][c])
}

// place fits the matrix from positions, measured from lo, to EPSG:4978 on a
// lattice over the box, and returns the largest distance it is off.
func (e *Encoder) place(lo, hi [3]int32) ([3][4]float64, float64, error) {
	const side = 5
	var size [3]float64 // at least 10 steps, so flat boxes have a direction too
	for a := range size {
		size[a] = max(float64(int64(hi[a])-int64(lo[a])), 10)
	}
	var at [][3]float64
	var xyz []float64
	for i := range side * side * 2 {
		g := [3]float64{float64(i%side) / (side - 1), float64(i/side%side) / (side - 1), float64(i / side / side)}
		at = append(at, g)
		for a := range g {
			xyz = append(xyz, (float64(lo[a])+g[a]*size[a])*e.grid.Scale[a]+e.grid.Offset[a])
		}
	}
	var m [3][4]float64
	if err := e.project(xyz); err != nil {
		return m, 0, err
	}
	n := float64(len(at))
	var worst [50]float64
	for row := range 3 {
		var mean float64
		for i := range at {
			mean += xyz[3*i+row] / n
		}
		constant := mean
		var slopes [3]float64
		for a := range 3 { // the lattice is regular, so the axes are independent
			var sum, squares float64
			for i, g := range at {
				sum += (g[a] - .5) * (xyz[3*i+row] - mean)
				squares += (g[a] - .5) * (g[a] - .5)
			}
			slopes[a] = sum / squares
			constant -= slopes[a] * .5
			m[row][a] = slopes[a] / (size[a] * e.grid.PositionStep())
		}
		m[row][3] = constant
		for i, g := range at {
			d := constant + slopes[0]*g[0] + slopes[1]*g[1] + slopes[2]*g[2] - xyz[3*i+row]
			worst[i] += d * d
		}
	}
	largest := math.Sqrt(slices.Max(worst[:]))
	if math.IsNaN(largest) || math.IsInf(largest, 0) {
		return m, 0, fmt.Errorf("the coordinates cannot be converted to EPSG:4978")
	}
	return m, largest, nil
}

// sortRecords orders the points of a tile by time, if they have one.
func sortRecords(records []record, lo [3]int32, byTime bool) {
	// The order of the points of a tile carries no meaning. Points recorded
	// one after another are alike, so this order compresses best.
	if !byTime {
		for i := range records {
			records[i].time, records[i].second = mortonKey(records[i].pos, lo)
		}
	}
	slices.SortStableFunc(records, func(a, b record) int {
		return cmp.Or(cmp.Compare(a.time, b.time), cmp.Compare(a.second, b.second))
	})
}

func (e *Encoder) writePNTS(records []record, lo, hi [3]int32, cols []column, wp plugin.WriterProvider, name string) error {
	n, step := len(records), e.grid.PositionStep()
	bits, shift := e.drawnGrid(lo, hi)
	// The drawn position is a multiple of 1<<shift steps, the nearest one, and
	// the low bits are the rest, from -half to half-1.
	half := int64(1) << shift >> 1
	step *= float64(int64(1) << shift)
	positions := make([]float32, 0, 3*n)
	low := make([]byte, 0, 3*n)
	for i := range records {
		for a, v := range records[i].pos {
			q := int64(v) - int64(lo[a])
			drawn := (q + half) >> shift
			positions = append(positions, float32(float64(drawn)*step))
			if shift > 0 {
				low = appendLow(low, q-drawn<<shift, shift)
			}
		}
	}
	types := make([]columnType, len(cols))
	components := make([]int, len(cols))
	offsets := make([]int64, len(cols))
	var data []byte
	batch, ids := map[string]any{}, map[string]int{}
	for c, col := range cols {
		for len(data)%2 != 0 {
			data = append(data, 0)
		}
		types[c], components[c], offsets[c] = col.typ, len(col.offsets), int64(len(data))
		for i := range records {
			for _, at := range col.offsets {
				data = append(data, records[i].values[at:at+col.size]...)
			}
		}
		component := [...]string{"UNSIGNED_BYTE", "BYTE", "UNSIGNED_SHORT", "SHORT"}[col.typ]
		batch[col.name()] = map[string]any{"byteOffset": 0, "type": col.vector(), "componentType": component}
		ids[col.name()] = c + 1
	}
	if shift > 0 {
		typ, component := lowType(shift), "BYTE"
		if typ == columnInt16 {
			component = "SHORT"
			if len(data)%2 != 0 {
				data = append(data, 0)
			}
		}
		types, components, offsets = append(types, typ), append(components, 3), append(offsets, int64(len(data)))
		data = append(data, low...)
		batch[positionLow] = map[string]any{"byteOffset": 0, "type": "VEC3", "componentType": component}
		ids[positionLow] = len(types)
	}
	encoded, err := encodeDraco(positions, bits, step, types, components, data, offsets)
	if err != nil {
		return err
	}
	feature := map[string]any{
		"POINTS_LENGTH": n,
		"POSITION":      map[string]any{"byteOffset": 0},
		"extensions": map[string]any{dracoExtension: map[string]any{
			"properties": map[string]int{"POSITION": 0}, "byteOffset": 0, "byteLength": len(encoded),
		}},
	}
	var batchJSON []byte
	if len(types) > 0 {
		batch["extensions"] = map[string]any{dracoExtension: map[string]any{"properties": ids}}
		if batchJSON, err = paddedJSON(batch, 0); err != nil {
			return err
		}
	}
	const headerSize = 28
	featureJSON, err := paddedJSON(feature, headerSize)
	if err != nil {
		return err
	}
	for len(encoded)%8 != 0 {
		encoded = append(encoded, 0)
	}
	out := append(make([]byte, 0, headerSize+len(featureJSON)+len(encoded)+len(batchJSON)), "pnts"...)
	for _, v := range []int{1, cap(out), len(featureJSON), len(encoded), len(batchJSON), 0} {
		out = binary.LittleEndian.AppendUint32(out, uint32(v))
	}
	out = append(append(append(out, featureJSON...), encoded...), batchJSON...)
	return writeAll(wp, name, out)
}

func writeAll(wp plugin.WriterProvider, name string, out []byte) error {
	f, err := wp(name)
	if err != nil {
		return err
	}
	if _, err := f.Write(out); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// paddedJSON encodes v with spaces at the end, so that it stops at a multiple
// of 8 bytes when it starts at the given position.
func paddedJSON(v any, start int) ([]byte, error) {
	b, err := json.Marshal(v)
	for err == nil && (start+len(b))%8 != 0 {
		b = append(b, ' ')
	}
	return b, err
}

// mortonKey orders points without GPS time along a Z-order curve.
func mortonKey(p, lo [3]int32) (uint64, uint32) {
	var key uint64
	for a := range p {
		v := uint64(int64(p[a])-int64(lo[a])) & 0x1fffff
		if int64(p[a])-int64(lo[a]) > 0x1fffff {
			v = 0x1fffff
		}
		v = (v | v<<32) & 0x1f00000000ffff
		v = (v | v<<16) & 0x1f0000ff0000ff
		v = (v | v<<8) & 0x100f00f00f00f00f
		v = (v | v<<4) & 0x10c30c30c30c30c3
		v = (v | v<<2) & 0x1249249249249249
		key |= v << a
	}
	return key, 0
}
