package pc

import (
	"encoding/binary"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/mfbonfigli/golaz"
	"github.com/mfbonfigli/gotiler/v3/tiler/model"
	"github.com/mfbonfigli/gotiler/v3/tiler/pointcloud"
)

// lasRecordBytes is the size of the standard fields of each point format.
var lasRecordBytes = [11]int{20, 28, 26, 34, 57, 63, 30, 36, 38, 59, 67}

// lasRecordPlan packs whole point records, see pointcloud.AttrLasRecord.
type lasRecordPlan struct {
	schema []model.AttributeDescriptor
	put    []func(dst []byte, p *golaz.Point)
	off    []int
	size   int
	grid   pointcloud.LasGrid
	arrays []string // the names of array fields, without the index
}

func newLasRecordPlan(r *golaz.Reader, crs string) (*lasRecordPlan, error) {
	h := r.Header()
	if int(h.PointDataFormat) >= len(lasRecordBytes) {
		return nil, fmt.Errorf("unsupported LAS point format %d", h.PointDataFormat)
	}
	pl := &lasRecordPlan{grid: pointcloud.LasGrid{
		Scale:  [3]float64{h.ScaleX, h.ScaleY, h.ScaleZ},
		Offset: [3]float64{h.OffsetX, h.OffsetY, h.OffsetZ},
		CRS:    crs,
	}}
	if w := r.WKT(); w != nil {
		pl.grid.WKT = w.CoordinateSystem
	}
	u8 := func(name string, f func(p *golaz.Point) uint8) {
		pl.add(name, model.AttributeUint8, func(d []byte, p *golaz.Point) { d[0] = f(p) })
	}
	u16 := func(name string, f func(p *golaz.Point) uint16) {
		pl.add(name, model.AttributeUint16, func(d []byte, p *golaz.Point) { binary.LittleEndian.PutUint16(d, f(p)) })
	}
	u32 := func(name string, t model.AttributeType, f func(p *golaz.Point) uint32) {
		pl.add(name, t, func(d []byte, p *golaz.Point) { binary.LittleEndian.PutUint32(d, f(p)) })
	}
	u32(pointcloud.AttrLasX, model.AttributeInt32, func(p *golaz.Point) uint32 { return uint32(p.RawX) })
	u32(pointcloud.AttrLasY, model.AttributeInt32, func(p *golaz.Point) uint32 { return uint32(p.RawY) })
	u32(pointcloud.AttrLasZ, model.AttributeInt32, func(p *golaz.Point) uint32 { return uint32(p.RawZ) })
	gps, color, nir, wave, extended := lasFormatCaps(h.PointDataFormat)
	flag := func(bit uint) func(p *golaz.Point) uint8 {
		return func(p *golaz.Point) uint8 { return p.ClassificationFlags >> bit & 1 }
	}
	u16(model.AttrIntensity, func(p *golaz.Point) uint16 { return p.Intensity })
	u8(model.AttrReturnNumber, func(p *golaz.Point) uint8 { return p.ReturnNumber })
	u8(model.AttrNumberOfReturns, func(p *golaz.Point) uint8 { return p.NumberOfReturns })
	u8(model.AttrSynthetic, flag(0))
	u8(model.AttrKeyPoint, flag(1))
	u8(model.AttrWithheld, flag(2))
	u8(model.AttrScanDirectionFlag, func(p *golaz.Point) uint8 { return b2u8(p.ScanDirectionFlag) })
	u8(model.AttrEdgeOfFlightLine, func(p *golaz.Point) uint8 { return b2u8(p.EdgeOfFlightLine) })
	u8(model.AttrClassification, func(p *golaz.Point) uint8 { return p.Classification })
	u8(model.AttrUserData, func(p *golaz.Point) uint8 { return p.UserData })
	u16(model.AttrPointSourceId, func(p *golaz.Point) uint16 { return p.PointSourceID })
	if extended {
		u8(model.AttrOverlap, flag(3))
		u8(model.AttrScannerChannel, func(p *golaz.Point) uint8 { v, _ := p.ScannerChannel(); return v })
		// golaz only returns degrees: 0.006 of a degree is one stored step.
		pl.add(model.AttrScanAngle, model.AttributeInt16, func(d []byte, p *golaz.Point) {
			binary.LittleEndian.PutUint16(d, uint16(int16(math.Round(p.ScanAngleDegrees/0.006))))
		})
	} else {
		pl.add(model.AttrScanAngle, model.AttributeInt8, func(d []byte, p *golaz.Point) { d[0] = uint8(int8(p.ScanAngleDegrees)) })
	}
	if gps {
		pl.add(model.AttrGpsTime, model.AttributeFloat64, func(d []byte, p *golaz.Point) {
			v, _ := p.GPSTime()
			binary.LittleEndian.PutUint64(d, math.Float64bits(v))
		})
	}
	if color {
		u16("red", func(p *golaz.Point) uint16 { v, _, _, _ := p.RGB(); return v })
		u16("green", func(p *golaz.Point) uint16 { _, v, _, _ := p.RGB(); return v })
		u16("blue", func(p *golaz.Point) uint16 { _, _, v, _ := p.RGB(); return v })
	}
	if nir {
		u16(model.AttrNir, func(p *golaz.Point) uint16 { v, _ := p.NIR(); return v })
	}
	if wave {
		u8(model.AttrWavePacketDescriptorIndex, func(p *golaz.Point) uint8 { v, _ := p.WavePacketDescriptorIndex(); return v })
		pl.add(model.AttrWaveformDataOffset, model.AttributeUint64, func(d []byte, p *golaz.Point) {
			v, _ := p.WaveformDataOffset()
			binary.LittleEndian.PutUint64(d, v)
		})
		u32(model.AttrWaveformPacketSize, model.AttributeUint32, func(p *golaz.Point) uint32 { v, _ := p.WaveformPacketSize(); return v })
		f32 := func(name string, f func(p *golaz.Point) float32) {
			u32(name, model.AttributeFloat32, func(p *golaz.Point) uint32 { return math.Float32bits(f(p)) })
		}
		f32(model.AttrReturnPointWaveformLocation, func(p *golaz.Point) float32 { v, _ := p.ReturnPointWaveformLocation(); return v })
		f32(model.AttrWaveformXT, func(p *golaz.Point) float32 { v, _, _, _ := p.WaveDirection(); return v })
		f32(model.AttrWaveformYT, func(p *golaz.Point) float32 { _, v, _, _ := p.WaveDirection(); return v })
		f32(model.AttrWaveformZT, func(p *golaz.Point) float32 { _, _, v, _ := p.WaveDirection(); return v })
	}
	extra := int(h.PointDataRecordLength) - lasRecordBytes[h.PointDataFormat]
	if extra < 0 {
		return nil, fmt.Errorf("point records of %d bytes are too short for point format %d", h.PointDataRecordLength, h.PointDataFormat)
	}
	if err := pl.addExtra(r.ExtraByteDescriptors(), extraByteRecords(r), extra); err != nil {
		return nil, err
	}
	return pl, nil
}

// addExtra adds the extra bytes of the record: the described scalars and
// arrays with their stored type, and every other byte by itself.
func (pl *lasRecordPlan) addExtra(descs []golaz.ExtraByteDescriptor, records [][]byte, total int) error {
	raw := func(name string, t model.AttributeType, at, size int) {
		pl.add(name, t, func(d []byte, p *golaz.Point) {
			if eb := p.ExtraBytes(); at+size <= len(eb) {
				copy(d, eb[at:at+size])
			}
		})
	}
	next := 0
	for _, d := range descs {
		t, count := model.AttributeUint8, int(d.ByteSize)
		if d.DataType >= 1 && d.DataType <= 30 {
			t, _ = lasExtraByteType((d.DataType-1)%10 + 1)
			count = int(d.DataType-1)/10 + 1
		}
		size, _ := model.AttributeTypeSize(t)
		if size*count != int(d.ByteSize) || int(d.ByteOffset) != next {
			return fmt.Errorf("extra field %q has an unexpected size", d.Name)
		}
		name := fieldName(d.Name)
		if count > 1 && reserved.MatchString(name+"_0") {
			name += "_field"
		}
		name = pl.freeName(name, count)
		for i := range count {
			n := name
			if count > 1 {
				n = fmt.Sprintf("%s_%d", name, i)
			}
			raw(n, t, next+i*size, size)
		}
		next += size * count
		if count > 1 {
			pl.arrays = append(pl.arrays, name)
		}
		if original := strings.TrimSpace(d.Name); !strings.EqualFold(original, name) {
			pl.grid.Fields = append(pl.grid.Fields, pointcloud.LasFieldScale{Name: name, Original: strings.ToValidUTF8(original, "?")})
		}
		if !d.HasScale && !d.HasOffset {
			continue
		}
		var record []byte // of this field: golaz only has the first scale and offset
		for len(records) > 0 && record == nil {
			if r := records[0]; r[2] == byte(d.DataType) && strings.TrimRight(string(r[4:36]), "\x00") == d.Name {
				record = r
			}
			records = records[1:]
		}
		for i := range count {
			s := pointcloud.LasFieldScale{Name: name, Scaled: true, Scale: 1}
			if count > 1 {
				s.Name = fmt.Sprintf("%s_%d", name, i)
			}
			if d.HasScale {
				s.Scale = d.Scale
				if record != nil {
					s.Scale = math.Float64frombits(binary.LittleEndian.Uint64(record[112+8*i:]))
				}
			}
			if d.HasOffset {
				s.Offset = d.Offset
				if record != nil {
					s.Offset = math.Float64frombits(binary.LittleEndian.Uint64(record[136+8*i:]))
				}
			}
			pl.grid.Fields = append(pl.grid.Fields, s)
		}
	}
	for ; next < total; next++ {
		raw(pl.freeName(fmt.Sprintf("extrabytes_%d", next), 1), model.AttributeUint8, next, 1)
	}
	return nil
}

// extraByteRecords returns the 192-byte descriptions of the extra fields.
func extraByteRecords(r *golaz.Reader) [][]byte {
	for _, v := range r.VLRs() {
		if v.UserID == "LASF_Spec" && v.RecordID == 4 {
			return slices.Collect(slices.Chunk(v.Data[:len(v.Data)/192*192], 192))
		}
	}
	return nil
}

// freeName returns the name, with a number behind it if the record already has
// a field of that name, or for an array one of that name and an index.
func (pl *lasRecordPlan) freeName(name string, count int) string {
	taken := func(name string) bool {
		return slices.Contains(pl.arrays, name) || slices.ContainsFunc(pl.schema, func(d model.AttributeDescriptor) bool {
			if d.Name == name {
				return true
			}
			for i := range count {
				if count > 1 && d.Name == fmt.Sprintf("%s_%d", name, i) {
					return true
				}
			}
			return false
		})
	}
	free := name
	for i := 2; taken(free); i++ {
		free = fmt.Sprintf("%s_v%d", name, i)
	}
	return free
}

var (
	underscores = regexp.MustCompile("__+")
	wordSuffix  = regexp.MustCompile("_w[0-9]+$")
	// Viewers use field names in shaders, and CesiumJS draws nothing when one is
	// a reserved word of GLSL ES 3.0 or an attribute that glTF defines.
	reserved = regexp.MustCompile("^(gl_.*|(color|texcoord|joints|weights|feature_id)_[0-9]+|position|normal|tangent|main|" +
		"const|uniform|layout|centroid|flat|smooth|break|continue|do|for|while|switch|case|default|if|else|in|out|inout|" +
		"float|int|uint|void|bool|true|false|invariant|discard|return|lowp|mediump|highp|precision|struct|" +
		"[biu]?vec[234]|mat[234](x[234])?|[iu]?sampler.*|" +
		"attribute|varying|coherent|volatile|restrict|readonly|writeonly|resource|atomic_uint|noperspective|patch|sample|" +
		"subroutine|common|partition|active|asm|class|union|enum|typedef|template|this|goto|inline|noinline|public|static|" +
		"extern|external|interface|long|short|double|half|fixed|unsigned|superp|input|output|[hdf]vec[234]|filter|[iu]?image.*|" +
		"sizeof|cast|namespace|using|" +
		"position_low)$") // a column of exact tiles
)

// fieldName folds a field name to a metadata identifier. The result has no
// double underscores, does not end like the 16-bit words of exact tiles and is
// not a reserved word in shaders.
func fieldName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, strings.ToLower(strings.TrimSpace(s)))
	s = strings.Trim(underscores.ReplaceAllString(s, "_"), "_")
	if s == "" || s[0] >= '0' && s[0] <= '9' {
		s = strings.TrimSuffix("f_"+s, "_")
	}
	if strings.HasPrefix(s, "bits_") {
		s = "f_" + s // ALL_POINTS_BITS_X holds the bits of field X
	}
	if wordSuffix.MatchString(s) || reserved.MatchString(s) {
		s += "_field"
	}
	return s
}

func (pl *lasRecordPlan) add(name string, t model.AttributeType, put func(dst []byte, p *golaz.Point)) {
	size, _ := model.AttributeTypeSize(t)
	pl.schema = append(pl.schema, model.AttributeDescriptor{Name: name, Type: t})
	pl.put = append(pl.put, put)
	pl.off = append(pl.off, pl.size)
	pl.size += size
}

func (pl *lasRecordPlan) encode(blob []byte, p *golaz.Point) {
	for i, put := range pl.put {
		put(blob[pl.off[i]:], p)
	}
}

// LasGrid implements pointcloud.LasGridProvider.
func (f *GoLasReader) LasGrid() (pointcloud.LasGrid, error) {
	if f.record == nil {
		return pointcloud.LasGrid{}, fmt.Errorf("the file was not read with %s", pointcloud.AttrLasRecord)
	}
	return f.record.grid, nil
}

// LasGrid implements pointcloud.LasGridProvider. The files must share one
// grid and the same fields: otherwise their values cannot be kept as they are
// in one tileset.
func (m *CombinedPointCloudReader) LasGrid() (pointcloud.LasGrid, error) {
	var grid pointcloud.LasGrid
	for i, r := range m.readers {
		p, ok := r.(pointcloud.LasGridProvider)
		if !ok {
			return grid, fmt.Errorf("exact output needs LAS or LAZ input")
		}
		g, err := p.LasGrid()
		if err != nil {
			return grid, err
		}
		if i == 0 {
			grid = g
		} else if grid.Scale != g.Scale || grid.Offset != g.Offset || !reflect.DeepEqual(grid.Fields, g.Fields) || m.remaps[i] != nil {
			return grid, fmt.Errorf("the input files have different scales, offsets or fields: convert them to separate tilesets")
		}
	}
	return grid, nil
}
