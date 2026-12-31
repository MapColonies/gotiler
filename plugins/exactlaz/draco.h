#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

// Column types: 0 uint8, 1 int8, 2 uint16, 3 int16. Returns 0 on success; the
// caller frees *out. Attribute 0 holds the positions, the columns follow.
int exactlaz_encode(int n, const float *positions, int bits, float range, int columns, const int *types, const int *components,
                    const uint8_t *data, const int64_t *offsets, uint8_t **out, int64_t *out_size);

// Decodes one attribute, for tests: floats, or int32 values when components is
// negative.
int exactlaz_decode(const uint8_t *in, int64_t size, int n, int attribute, int components, void *out);

#ifdef __cplusplus
}
#endif
