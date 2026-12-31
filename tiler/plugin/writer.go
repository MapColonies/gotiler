package plugin

import (
	"io"

	"github.com/mfbonfigli/gotiler/v3/tiler/model"
	"github.com/mfbonfigli/gotiler/v3/tiler/pointcloud"
	"github.com/mfbonfigli/gotiler/v3/tiler/tree"
	"github.com/mfbonfigli/gotiler/v3/version"
)

const (
	// EncoderPNTS writes 3D Tiles 1.0 PNTS content.
	EncoderPNTS = "pnts"

	// EncoderGLB writes uncompressed 3D Tiles 1.1 GLB content.
	EncoderGLB = "glb"
)

// WriterProvider creates a writable destination for a tileset-relative output
// filename, such as "data/d.glb" or "tileset.json".
type WriterProvider func(filename string) (io.WriteCloser, error)

// WriterMiddleware wraps a WriterProvider. Use it for concerns that should sit
// between the core writer and its destination, such as client-side encryption.
type WriterMiddleware func(WriterProvider) WriterProvider

// WriterFinalizer performs work that must happen after all tile content and
// tileset.json have been written, such as closing an archive index.
type WriterFinalizer interface {
	Finalize() error
}

// GeometryEncoder encodes a tree node into tile content.
type GeometryEncoder interface {
	Write(n tree.Node, wp WriterProvider, prefix string) error
	TilesetVersion() version.TilesetVersion
	ContentFilename() string
}

// GeometryEncoderFactory creates a geometry encoder for an attribute set. The
// encoder determines its own tileset version and output filename.
type GeometryEncoderFactory func(attrs model.Attributes) GeometryEncoder

// ChainWriterMiddleware applies middlewares to a writer provider in order.
func ChainWriterMiddleware(base WriterProvider, middlewares ...WriterMiddleware) WriterProvider {
	next := base
	for _, middleware := range middlewares {
		if middleware != nil {
			next = middleware(next)
		}
	}
	return next
}

// Projection converts a flat X,Y,Z slice in place from the reference system of
// the input to EPSG:4978. It is safe for concurrent use.
type Projection func(flatCoords []float64) error

// TilePiece is one content file with points on the integer grid of the LAS
// file. A node has several when one matrix cannot place all its points well.
type TilePiece struct {
	// Content is the name of the file in the data folder.
	Content string
	// Min and Max are the integer bounds of the points.
	Min, Max [3]int32
	// ToECEF places the positions of the file in EPSG:4978, as rows of a
	// matrix. The positions are (integer - Min) * LasGrid.PositionStep.
	ToECEF [3][4]float64
}

// LasGridEncoder is a GeometryEncoder that keeps the integer coordinates of
// LAS/LAZ files. It needs points read with pointcloud.AttrLasRecord, and the
// writer places every file it writes with a transform of its own.
type LasGridEncoder interface {
	GeometryEncoder
	// UseLasGrid is called once before the first tile.
	UseLasGrid(grid pointcloud.LasGrid, project Projection)
	WritePieces(n tree.Node, wp WriterProvider, prefix string) ([]TilePiece, error)
	// TilesetExtensions names the 3D Tiles extensions of the content.
	TilesetExtensions() []string
	// GLTFContent reports whether the files are glTF. Their axes are those of
	// the LAS file, with z up. The writer turns the tiles for 3D Tiles 1.1,
	// which reads glTF as y-up, and also writes a 3D Tiles 2.0 draft tileset.
	GLTFContent() bool
}

// StoredOnce reports whether a LasGridEncoder leaves the field out of the
// tiles, because all points have the same bits in it, for the writer to put
// the value in the tileset metadata.
func StoredOnce(s model.AttributeSummary) bool { return s.Constant }
