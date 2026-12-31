package pc

import (
	"encoding/binary"
	"math"
	"slices"
	"testing"

	"github.com/mfbonfigli/golaz"
	"github.com/mfbonfigli/gotiler/v3/tiler/pointcloud"
)

func TestFieldNamesCanBeUsedInShaders(t *testing.T) {
	for name, want := range map[string]string{
		"Reflectance": "reflectance", "Deviation [dB]": "deviation_db", "a__b": "a_b", "9x": "f_9x",
		"filter": "filter_field", "sample": "sample_field", "vec3": "vec3_field", "gl_x": "gl_x_field",
		"position": "position_field", "color_0": "color_0_field", "time_w0": "time_w0_field", "filters": "filters", "Position Low": "position_low_field", "bits_x": "f_bits_x",
	} {
		if got := fieldName(name); got != want {
			t.Errorf("%q becomes %q, want %q", name, got, want)
		}
	}
}

func TestExtraFieldsKeepEveryScale(t *testing.T) {
	record := make([]byte, 192)
	record[2] = 23 // three uint16
	copy(record[4:], "amp")
	for i, v := range []float64{.5, .25, .125, 1, 2, 3} {
		binary.LittleEndian.PutUint64(record[112+8*i:], math.Float64bits(v))
	}
	pl := &lasRecordPlan{}
	err := pl.addExtra([]golaz.ExtraByteDescriptor{
		{Name: "amp", DataType: 23, ByteSize: 6, HasScale: true, HasOffset: true, Scale: .5, Offset: 1},
		{Name: "Amp ", DataType: 3, ByteSize: 2, ByteOffset: 6, HasScale: true, Scale: 9},
	}, [][]byte{record}, 8)
	if err != nil {
		t.Fatal(err)
	}
	want := []pointcloud.LasFieldScale{
		{Name: "amp_0", Scaled: true, Scale: .5, Offset: 1},
		{Name: "amp_1", Scaled: true, Scale: .25, Offset: 2},
		{Name: "amp_2", Scaled: true, Scale: .125, Offset: 3},
		{Name: "amp_v2", Original: "Amp"},
		{Name: "amp_v2", Scaled: true, Scale: 9},
	}
	if !slices.Equal(pl.grid.Fields, want) {
		t.Errorf("got %+v, want %+v", pl.grid.Fields, want)
	}
}
