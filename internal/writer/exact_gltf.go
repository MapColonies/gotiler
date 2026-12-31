package writer

import (
	"encoding/json"
	"fmt"

	"github.com/mfbonfigli/gotiler/v3/internal/tileset"
	"github.com/mfbonfigli/gotiler/v3/tiler/plugin"
)

// DraftTilesetFilename is the entry file for the 3D Tiles 2.0 draft.
const DraftTilesetFilename = "root.tileset.gltf"

// turnTiles changes the axes of the tiles of a tileset, so that content that 3D
// Tiles 1.1 turns from y-up to z-up is drawn as it is. With t the turn of
// 1.1, tiles hold their boxes and children in axes turned by t.
func turnTiles(tile *tileset.Tile, root bool) {
	if m := tile.Transform; m != nil || root {
		if m == nil {
			m = &[16]float64{0: 1, 5: 1, 10: 1, 15: 1}
		}
		// Undo the turn before the transform: column y becomes -z, z becomes y.
		turned := *m
		for r := range 4 {
			turned[4+r], turned[8+r] = -m[8+r], m[4+r]
		}
		if !root {
			// And repeat it after, for the axes of the parent.
			for c := range 4 {
				y, z := turned[4*c+1], turned[4*c+2]
				turned[4*c+1], turned[4*c+2] = -z, y
			}
		}
		for i := range turned {
			turned[i] += 0 // no negative zeros in the file
		}
		tile.Transform = &turned
	}
	b := &tile.Box // its axes are along those of the tile
	b[1], b[2] = -b[2]+0, b[1]
	b[7], b[11] = b[11], b[7]
	for _, c := range tile.Children {
		turnTiles(c, false)
	}
}

// writeDraftTileset writes the tiles as one glTF file, as in the draft of 3D
// Tiles 2.0. Tiles are nodes, and their content is an external asset.
func writeDraftTileset(wp plugin.WriterProvider, root *tileset.Tile, schema TilesetSchema, metadata TilesetMetadata) error {
	const (
		tilesExtension    = "3DTILES_tileset"
		crsExtension      = "EXT_geospatial_crs"
		wkidExtension     = "EXT_geospatial_crs_wkid"
		metadataExtension = "EXT_structural_metadata"
	)
	type object = map[string]any
	var nodes, shapes, files, assets []object
	shapeOf := map[[3]float64]int{}
	var add func(t *tileset.Tile, isRoot bool) int
	add = func(t *tileset.Tile, isRoot bool) int {
		size := [3]float64{2 * t.Box[3], 2 * t.Box[7], 2 * t.Box[11]}
		shape, ok := shapeOf[size]
		if !ok {
			shape = len(shapes)
			shapeOf[size] = shape
			shapes = append(shapes, object{"type": "box", "box": object{"size": size}})
		}
		tile := object{"geometricError": t.GeometricError}
		if isRoot {
			tile["refine"] = t.Refine
		}
		extensions := object{tilesExtension: tile}
		if t.Metadata != nil {
			extensions[metadataExtension] = t.Metadata
		}
		node := object{"boundingVolume": object{"shape": shape, "translation": t.Box[:3]}, "extensions": extensions}
		if t.Transform != nil {
			node["matrix"] = t.Transform
		}
		if t.Content != "" {
			files = append(files, object{"mimeType": "model/gltf-binary", "uri": t.Content})
			assets = append(assets, object{"file": len(files) - 1})
			node["externalAsset"] = len(assets) - 1
		}
		id := len(nodes)
		nodes = append(nodes, node)
		var children []int
		for _, c := range t.Children {
			children = append(children, add(c, false))
		}
		if children != nil {
			node["children"] = children
		}
		return id
	}
	add(root, true)
	data, err := json.Marshal(object{
		"asset":              object{"version": "2.1", "generator": "gotiler"},
		"extensionsUsed":     []string{tilesExtension, crsExtension, wkidExtension, metadataExtension},
		"extensionsRequired": []string{tilesExtension, crsExtension},
		"scene":              0,
		"scenes":             []object{{"nodes": []int{0}}},
		"nodes":              nodes,
		"shapes":             shapes,
		"files":              files,
		"externalAssets":     assets,
		"extensions": object{
			tilesExtension:    object{"geometricError": root.GeometricError, "extensions": object{metadataExtension: metadata}},
			crsExtension:      object{"format": "wkid", "extensions": object{wkidExtension: object{"authority": "EPSG", "wkid": 4978}}},
			metadataExtension: object{"schema": schema},
		},
	})
	if err != nil {
		return fmt.Errorf("could not encode %s: %w", DraftTilesetFilename, err)
	}
	out, err := wp(DraftTilesetFilename)
	if err != nil {
		return err
	}
	if _, err := out.Write(data); err != nil {
		_ = out.Close()
		return fmt.Errorf("could not write %s: %w", DraftTilesetFilename, err)
	}
	return out.Close()
}
