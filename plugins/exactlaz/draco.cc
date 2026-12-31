#include "draco.h"

#include <cstdlib>
#include <cstring>

#include "draco/compression/decode.h"
#include "draco/compression/expert_encode.h"
#include "draco/point_cloud/point_cloud_builder.h"

static draco::DataType data_type(int t) {
  switch (t) {
    case 0: return draco::DT_UINT8;
    case 1: return draco::DT_INT8;
    case 2: return draco::DT_UINT16;
    default: return draco::DT_INT16;
  }
}

extern "C" int exactlaz_encode(int n, const float *positions, int bits, float range, int columns, const int *types, const int *components,
                               const uint8_t *data, const int64_t *offsets, uint8_t **out, int64_t *out_size) {
  draco::PointCloudBuilder builder;
  builder.Start(n);
  const int position = builder.AddAttribute(draco::GeometryAttribute::POSITION, 3, draco::DT_FLOAT32);
  if (position != 0) return 1;
  builder.SetAttributeValuesForAllPoints(position, positions, 0);
  for (int c = 0; c < columns; c++) {
    if (builder.AddAttribute(draco::GeometryAttribute::GENERIC, components[c], data_type(types[c])) != c + 1) return 1;
    builder.SetAttributeValuesForAllPoints(c + 1, data + offsets[c], 0);
  }
  // no deduplication: every point stays, in this order
  std::unique_ptr<draco::PointCloud> cloud = builder.Finalize(false);
  if (!cloud) return 2;
  draco::ExpertEncoder encoder(*cloud);
  encoder.SetSpeedOptions(0, 0);
  encoder.SetEncodingMethod(draco::POINT_CLOUD_SEQUENTIAL_ENCODING);
  const float origin[3] = {0, 0, 0};
  encoder.SetAttributeExplicitQuantization(position, bits, 3, origin, range);
  draco::EncoderBuffer buffer;
  if (!encoder.EncodeToBuffer(&buffer).ok()) return 3;
  *out = static_cast<uint8_t *>(malloc(buffer.size()));
  if (*out == nullptr) return 4;
  memcpy(*out, buffer.data(), buffer.size());
  *out_size = buffer.size();
  return 0;
}

extern "C" int exactlaz_decode(const uint8_t *in, int64_t size, int n, int attribute, int components, void *out) {
  draco::DecoderBuffer buffer;
  buffer.Init(reinterpret_cast<const char *>(in), size);
  draco::Decoder decoder;
  auto result = decoder.DecodePointCloudFromBuffer(&buffer);
  if (!result.ok()) return 1;
  std::unique_ptr<draco::PointCloud> cloud = std::move(result).value();
  const draco::PointAttribute *a = cloud->GetAttributeByUniqueId(attribute);
  if (a == nullptr || static_cast<int>(cloud->num_points()) != n) return 2;
  for (draco::PointIndex i(0); i < static_cast<uint32_t>(n); ++i) {
    if (components > 0) {
      a->GetMappedValue(i, static_cast<float *>(out) + components * i.value());
    } else {
      if (!a->ConvertValue<int32_t>(a->mapped_index(i), -components, static_cast<int32_t *>(out) + static_cast<int64_t>(-components) * i.value())) return 3;
    }
  }
  return 0;
}
