package exactlaz

/*
#cgo pkg-config: draco
#cgo CXXFLAGS: -std=c++17 -O2
#include <stdlib.h>
#include "draco.h"
*/
import "C"

import (
	"fmt"
	"unsafe"
)

type columnType int

const (
	columnUint8 columnType = iota
	columnInt8
	columnUint16
	columnInt16
)

// encodeDraco compresses positions, multiples of step below 2^bits, and the
// columns stored one after another in data. Nothing is lost: the quantization
// grid is the grid of the positions.
func encodeDraco(positions []float32, bits int, step float64, types []columnType, components []int, data []byte, offsets []int64) ([]byte, error) {
	ctypes, ccomponents := make([]C.int, len(types)+1), make([]C.int, len(types)+1)
	for i, t := range types {
		ctypes[i], ccomponents[i] = C.int(t), C.int(components[i])
	}
	offsets = append(offsets[:len(offsets):len(offsets)], 0)
	data = append(data[:len(data):len(data)], 0)
	var out *C.uint8_t
	var size C.int64_t
	code := C.exactlaz_encode(C.int(len(positions)/3), (*C.float)(unsafe.Pointer(&positions[0])), C.int(bits),
		C.float(float64(int64(1)<<bits-1)*step), C.int(len(types)), &ctypes[0], &ccomponents[0], (*C.uint8_t)(&data[0]), (*C.int64_t)(&offsets[0]), &out, &size)
	if code != 0 {
		return nil, fmt.Errorf("draco encoding failed with code %d", int(code))
	}
	defer C.free(unsafe.Pointer(out))
	return C.GoBytes(unsafe.Pointer(out), C.int(size)), nil
}

func decodeDracoPositions(data []byte, n int) ([]float32, error) {
	out := make([]float32, 3*n)
	if code := C.exactlaz_decode((*C.uint8_t)(&data[0]), C.int64_t(len(data)), C.int(n), 0, 3, unsafe.Pointer(&out[0])); code != 0 {
		return nil, fmt.Errorf("draco decoding failed with code %d", int(code))
	}
	return out, nil
}

func decodeDracoColumn(data []byte, n, components, attribute int) ([]int32, error) {
	out := make([]int32, n*components)
	if code := C.exactlaz_decode((*C.uint8_t)(&data[0]), C.int64_t(len(data)), C.int(n), C.int(attribute), C.int(-components), unsafe.Pointer(&out[0])); code != 0 {
		return nil, fmt.Errorf("draco decoding failed with code %d", int(code))
	}
	return out, nil
}
