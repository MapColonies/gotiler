package exactlaz

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/mfbonfigli/gotiler/v3/plugins/compression"
	"github.com/mfbonfigli/gotiler/v3/tiler/plugin"
)

const (
	meshoptExtension  = "KHR_meshopt_compression"
	metadataExtension = "EXT_structural_metadata"
	quantizeExtension = "KHR_mesh_quantization"

	gltfFloat32 = 5126
	arrayBuffer = 34962
)

// gltfTypes has the glTF and the metadata component type of a columnType.
var gltfTypes = map[columnType]struct {
	component int
	metadata  string
}{
	columnUint8:  {5121, "UINT8"},
	columnInt8:   {5120, "INT8"},
	columnUint16: {5123, "UINT16"},
	columnInt16:  {5122, "INT16"},
}

type jsonObject = map[string]any

// glbBuilder collects the compressed views of a .glb file.
type glbBuilder struct {
	count             int
	body              []byte
	views, accessors  []any
	uncompressedBytes int
}

// add compresses data, which has one element of stride bytes per point.
func (b *glbBuilder) add(data []byte, stride int, filter string, accessor jsonObject) int {
	start := len(b.body)
	b.body = compression.EncodeMeshoptAttributesV1(b.body, data, b.count, stride)
	meshopt := jsonObject{
		"buffer": 0, "byteOffset": start, "byteLength": len(b.body) - start, "byteStride": stride,
		"count": b.count, "mode": "ATTRIBUTES",
	}
	if filter != "" {
		meshopt["filter"] = filter
	}
	b.views = append(b.views, jsonObject{
		"buffer": 1, "byteOffset": b.uncompressedBytes, "byteLength": len(data), "byteStride": stride,
		"target": arrayBuffer, "extensions": jsonObject{meshoptExtension: meshopt},
	})
	for len(b.body)%4 != 0 {
		b.body = append(b.body, 0)
	}
	b.uncompressedBytes += len(data)
	accessor["bufferView"], accessor["count"] = len(b.views)-1, b.count
	b.accessors = append(b.accessors, accessor)
	return len(b.accessors) - 1
}

// addPositions stores the grid positions measured from lo as whole numbers.
// They are multiples of 1<<shift, and the rest is returned for positionLow.
func (b *glbBuilder) addPositions(records []record, lo, hi [3]int32, shift int) (accessor int, low []byte) {
	half := int64(1) << shift >> 1
	drawn := func(v int32, a int) int64 { return (int64(v) - int64(lo[a]) + half) >> shift }
	var size [3]int64
	for a := range size {
		size[a] = drawn(hi[a], a) << shift
	}
	position := jsonObject{"type": "VEC3", "min": [3]int{}, "max": size}
	if max(size[0], size[1], size[2]) <= math.MaxUint16 {
		data := make([]byte, 0, 8*len(records))
		for i := range records {
			for a, v := range records[i].pos {
				data = binary.LittleEndian.AppendUint16(data, uint16(drawn(v, a)))
			}
			data = append(data, 0, 0)
		}
		position["componentType"] = gltfTypes[columnUint16].component
		return b.add(data, 8, "", position), nil
	}
	// The filter makes a float of 24 bits, with a sign, and an exponent in the
	// high byte. That is exact, as drawn has at most drawnBitsGLB.
	data := make([]byte, 0, 12*len(records))
	for i := range records {
		for a, v := range records[i].pos {
			d := drawn(v, a)
			data = binary.LittleEndian.AppendUint32(data, uint32(d)|uint32(shift)<<24)
			if shift > 0 {
				low = appendLow(low, int64(v)-int64(lo[a])-d<<shift, shift)
			}
		}
		for len(low)%4 != 0 {
			low = append(low, 0) // glTF aligns attributes to 4 bytes
		}
	}
	position["componentType"] = gltfFloat32
	return b.add(data, 12, "EXPONENTIAL", position), low
}

func (b *glbBuilder) addColumn(records []record, col column) int {
	n := len(col.offsets)
	stride := (n*col.size + 3) &^ 3 // glTF aligns attributes to 4 bytes
	data := make([]byte, stride*len(records))
	for i := range records {
		for c, at := range col.offsets {
			copy(data[i*stride+c*col.size:], records[i].values[at:at+col.size])
		}
	}
	return b.add(data, stride, "", jsonObject{"type": col.vector(), "componentType": gltfTypes[col.typ].component})
}

// writeGLB writes sorted records as a glTF tile with KHR_meshopt_compression.
// POSITION holds the integers of the LAS grid, measured from lo, and the node
// scales them. Tiles with very wide grids have the low bits in positionLow.
func (e *Encoder) writeGLB(records []record, lo, hi [3]int32, cols []column, wp plugin.WriterProvider, name string) error {
	b := &glbBuilder{count: len(records)}
	_, shift := e.drawnGrid(lo, hi)
	position, low := b.addPositions(records, lo, hi, shift)
	attributes := jsonObject{"POSITION": position}
	properties, sources := jsonObject{}, jsonObject{}
	for _, col := range cols {
		name := col.gltfName()
		property := jsonObject{"type": col.vector(), "componentType": gltfTypes[col.typ].metadata, "required": true}
		id := name
		if strings.Contains(name, "__") {
			// CesiumJS uses the id in shaders, where double underscores are
			// not allowed.
			id = strings.ReplaceAll(name, "__", "_AND_")
			for properties[id] != nil {
				id += "_2"
			}
			property["name"] = name
		}
		attributes["_"+id] = b.addColumn(records, col)
		properties[id] = property
		sources[id] = jsonObject{"attribute": "_" + id}
	}
	if shift > 0 {
		typ := gltfTypes[lowType(shift)]
		attributes["_"+positionLow] = b.add(low, len(low)/len(records), "", jsonObject{"type": "VEC3", "componentType": typ.component})
		properties[positionLow] = jsonObject{"type": "VEC3", "componentType": typ.metadata, "required": true}
		sources[positionLow] = jsonObject{"attribute": "_" + positionLow}
	}
	primitive := jsonObject{"mode": 0, "attributes": attributes}
	step := e.grid.PositionStep()
	doc := jsonObject{
		"asset":              jsonObject{"version": "2.0"},
		"extensionsUsed":     []string{meshoptExtension, quantizeExtension},
		"extensionsRequired": []string{meshoptExtension, quantizeExtension},
		"scene":              0,
		"scenes":             []any{jsonObject{"nodes": []int{0}}},
		"nodes":              []any{jsonObject{"mesh": 0, "scale": [3]float64{step, step, step}}},
		"meshes":             []any{jsonObject{"primitives": []any{primitive}}},
		"accessors":          b.accessors,
		"bufferViews":        b.views,
		"buffers": []any{
			jsonObject{"byteLength": len(b.body)},
			jsonObject{"byteLength": b.uncompressedBytes, "extensions": jsonObject{meshoptExtension: jsonObject{"fallback": true}}},
		},
	}
	if len(properties) > 0 {
		doc["extensionsUsed"] = []string{meshoptExtension, quantizeExtension, metadataExtension}
		doc["extensions"] = jsonObject{metadataExtension: jsonObject{
			"schema":             jsonObject{"id": "laz", "classes": jsonObject{"point": jsonObject{"properties": properties}}},
			"propertyAttributes": []any{jsonObject{"class": "point", "properties": sources}},
		}}
		primitive["extensions"] = jsonObject{metadataExtension: jsonObject{"propertyAttributes": []int{0}}}
	}
	text, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	for len(text)%4 != 0 {
		text = append(text, ' ')
	}
	total := 28 + len(text) + len(b.body)
	if uint64(total) > math.MaxUint32 {
		return fmt.Errorf("the tile is larger than 4 GB")
	}
	out := append(make([]byte, 0, total), "glTF"...)
	out = binary.LittleEndian.AppendUint32(out, 2)
	out = binary.LittleEndian.AppendUint32(out, uint32(total))
	out = binary.LittleEndian.AppendUint32(out, uint32(len(text)))
	out = append(append(out, "JSON"...), text...)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(b.body)))
	out = append(append(out, "BIN\x00"...), b.body...)
	return writeAll(wp, name, out)
}
