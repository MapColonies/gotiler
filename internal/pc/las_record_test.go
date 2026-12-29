package pc

import "testing"

func TestFieldNamesCanBeUsedInShaders(t *testing.T) {
	for name, want := range map[string]string{
		"Reflectance": "reflectance", "Deviation [dB]": "deviation_db", "a__b": "a_b", "9x": "f_9x",
		"filter": "filter_field", "sample": "sample_field", "vec3": "vec3_field", "gl_x": "gl_x_field",
		"position": "position_field", "color_0": "color_0_field", "time_w0": "time_w0_field", "filters": "filters",
	} {
		if got := fieldName(name); got != want {
			t.Errorf("%q becomes %q, want %q", name, got, want)
		}
	}
}
