package pointcloud

// AttrLasRecord is a pseudo attribute that asks a LAS/LAZ reader for the whole
// point record with the original bits of every field, in place of a selection
// of fields. The integer coordinates come first, as AttrLasX, AttrLasY and
// AttrLasZ.
const (
	AttrLasRecord = "las:record"
	AttrLasX      = "las:x"
	AttrLasY      = "las:y"
	AttrLasZ      = "las:z"
)

// LasGrid describes the integer coordinates of a LAS/LAZ file:
// coordinate = integer * Scale + Offset, in the reference system CRS.
type LasGrid struct {
	Scale  [3]float64
	Offset [3]float64
	// CRS is the reference system the points are converted from.
	CRS string
	// WKT is the reference system text stored in the file, if any.
	WKT string
	// Fields holds the extra fields with a scale, an offset or another name.
	Fields []LasFieldScale
}

// PositionStep isthe length of one integer step in the positions of exact
// tiles, on every axis. The matrices of the tiles give it the real length on
// each axis, so any scale works. It is a power of two, because readers get
// positions back from Draco with 32-bit floats: with any other step, rounding
// can move a point to the next step in wide tiles.
func (g LasGrid) PositionStep() float64 { return 1.0 / 1024 }

// LasFieldScale describes an extra field, which is stored with its raw value.
type LasFieldScale struct {
	Name     string
	Original string // the name in the file, if Name is not the same
	// Scaled is set if the file gives the field a scale or an offset.
	Scaled        bool
	Scale, Offset float64
}

// LasGridProvider is implemented by readers whose points were read with
// AttrLasRecord.
type LasGridProvider interface {
	LasGrid() (LasGrid, error)
}
