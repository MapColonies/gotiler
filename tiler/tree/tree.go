package tree

import (
	"context"

	"github.com/mfbonfigli/gotiler/v3/tiler/coord"
	"github.com/mfbonfigli/gotiler/v3/tiler/geom"
	"github.com/mfbonfigli/gotiler/v3/tiler/model"
	"github.com/mfbonfigli/gotiler/v3/tiler/mutator"
	"github.com/mfbonfigli/gotiler/v3/tiler/pointcloud"
)

// Options contains the tree-specific settings for one tiling run.
type Options struct {
	NumWorkers            int
	PointsPerTile         int
	RefineMode            model.RefineMode
	InitialGeometricError float64
	// ParentPoints is the most points a node takes from its children, 0 for
	// half of theirs.
	ParentPoints int
	// ParentSize is the largest side in meters of nodes that take points from
	// their children, 0 for any.
	ParentSize float64
	// Attributes is the full set that readers/tree storage should carry:
	// output attributes plus mutator-only input attributes.
	Attributes model.Attributes
	// OutputAttributes is the user-selected set that may be exported to tiles.
	OutputAttributes model.Attributes
}

// Provider creates a Tree for one tiling run.
type Provider func(opts Options, output string) Tree

// Tree represents a point-cloud spatial hierarchy usable by the tiler.
type Tree interface {
	Phases() []PhaseInfo
	Load(pointcloud.Reader, coord.ConverterFactory, mutator.Mutator, context.Context, ProgressReporter) error
	Build(ctx context.Context, reporter ProgressReporter) error
	RootNode() Node
	Dispose() error
}

// Node models one tile node in a Tree.
type Node interface {
	BoundingBox() geom.BoundingBox
	ChildrenAt(i uint8) Node
	Points() (geom.PointList, error)
	TotalNumberOfPoints() int
	NumberOfPoints() int
	IsRoot() bool
	IsLeaf() bool
	GeometricError() float64
	ToParentCRS() *model.Transform
	RefineMode() model.RefineMode
}

// AttributeSummaryProvider is implemented by trees or nodes that carry
// resolved generic attribute metadata for encoders.
type AttributeSummaryProvider interface {
	AttributeSummaries() []model.AttributeSummary
}
