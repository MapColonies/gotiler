# Exact LAZ tiles

`gotiler pcloud --exact -o out file.laz` writes 3D Tiles 1.1 in which every point and every field of a LAS or LAZ file can be read back bit for bit.

The tiles are `.pnts` files with the `3DTILES_draco_point_compression` extension.

- **Coordinates.** LAZ integer = `LAZ_ORIGIN` of the tile + round(`POSITION` / `POSITION_STEP`) + `POSITION_LOW`. Multiply by `LAZ_SCALE` and add `LAZ_OFFSET` for the coordinate. The constants are in the metadata of `tileset.json`, and `POSITION_LOW` only exists in tiles more than 65,535 steps wide, because CesiumJS draws points with more than 16 bits in wrong places.
- **Drawing.** Points are drawn within 2 cm of their place, and in the detailed tiles within about 1 mm. The matrix of a file is flat and the earth is not, so wide tiles are written as several files. Tiles more than 1 km wide only group others and have no points. A view of a very large survey from far away therefore loads every 1 km tile: write surveys of hundreds of square kilometers as several tilesets.
- **Fields wider than 16 bits**, such as GPS time, are split in 16-bit words `X_W0` (lowest), `X_W1` and so on. `.pnts` tiles have no 64-bit integers.
- **Vectors.** A column named `A__B__C` holds A, B and C. Columns are only joined when a file has more fields than WebGL can draw, which is 16 with the position and color.
- **Fields with one value for all points** are stored once, in the metadata: `ALL_POINTS_X`, or `ALL_POINTS_BITS_X` in hexadecimal where a JSON number could change the value.
- **Scan angle** is the stored integer. In point formats 6 to 10 one step is 0.006 degrees.
- **Extra fields** keep their stored type. `FIELD_SCALE_X`, `FIELD_OFFSET_X` and `FIELD_NAME_X` hold their scale, offset and original name. In an array field each value has its own scale and offset: `FIELD_SCALE_X_0` belongs to `X_0`. A name that shaders cannot use, such as `filter`, becomes `FILTER_FIELD`.

Not kept: the order of the points, waveform packets and other records outside the points, and header fields other than the scale, offset and reference system.

All input files of one tileset need the same scale, offset and fields. Options that drop or change points cannot be combined with `--exact`.

## Building

The package needs the Draco 1.5 C++ library, found with `pkg-config draco`. The Docker and macOS builds install it with vcpkg and link it statically.
