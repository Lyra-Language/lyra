// The C++ half of `bindings.draco`: Google's Draco decoder behind a handful of C functions,
// so Lyra calls it as it calls any C library. A mesh is decoded once into a handle; its
// triangles and its attributes (by Draco's unique id, as glTF's KHR_draco_mesh_compression
// names them) are then copied out into arrays Lyra owns, and the handle freed.

#include <cstdint>
#include <limits>
#include <memory>

#include "draco/compression/decode.h"
#include "draco/mesh/mesh.h"

namespace {

// Integers glTF reads as normalized (a colour in bytes, say) but Draco's attribute does not
// mark so: scaled here, as glTF has it, to 0–1 (or -1–1 for a signed type).
template <typename T>
float normalized(T v) {
  float max = static_cast<float>(std::numeric_limits<T>::max());
  float f = static_cast<float>(v) / max;
  return f < -1.0f ? -1.0f : f;
}

bool integral_normalized(const draco::PointAttribute *a, draco::AttributeValueIndex i,
                         float *out) {
  int n = a->num_components();
  const uint8_t *p = a->GetAddress(i);
  for (int c = 0; c < n; c++) {
    switch (a->data_type()) {
      case draco::DT_INT8: out[c] = normalized(reinterpret_cast<const int8_t *>(p)[c]); break;
      case draco::DT_UINT8: out[c] = normalized(reinterpret_cast<const uint8_t *>(p)[c]); break;
      case draco::DT_INT16: out[c] = normalized(reinterpret_cast<const int16_t *>(p)[c]); break;
      case draco::DT_UINT16: out[c] = normalized(reinterpret_cast<const uint16_t *>(p)[c]); break;
      case draco::DT_INT32: out[c] = normalized(reinterpret_cast<const int32_t *>(p)[c]); break;
      case draco::DT_UINT32: out[c] = normalized(reinterpret_cast<const uint32_t *>(p)[c]); break;
      default: return false;
    }
  }
  return true;
}

}  // namespace

extern "C" {

// The mesh `bytes` hold decoded, or NULL where they are not a Draco mesh (a point cloud
// included) or do not decode.
void *lyra_draco_decode(const uint8_t *bytes, int64_t size) {
  if (bytes == nullptr || size <= 0) return nullptr;
  draco::DecoderBuffer buffer;
  buffer.Init(reinterpret_cast<const char *>(bytes), static_cast<size_t>(size));
  draco::Decoder decoder;
  auto decoded = decoder.DecodeMeshFromBuffer(&buffer);
  if (!decoded.ok()) return nullptr;
  std::unique_ptr<draco::Mesh> mesh = std::move(decoded).value();
  return mesh.release();
}

void lyra_draco_free(void *mesh) { delete static_cast<draco::Mesh *>(mesh); }

int64_t lyra_draco_points(void *mesh) { return static_cast<draco::Mesh *>(mesh)->num_points(); }

int64_t lyra_draco_faces(void *mesh) { return static_cast<draco::Mesh *>(mesh)->num_faces(); }

// The triangles' corners, three to a face, into `out` (faces × 3 of them).
void lyra_draco_indices(void *mesh, uint32_t *out) {
  auto *m = static_cast<draco::Mesh *>(mesh);
  for (draco::FaceIndex f(0); f < m->num_faces(); ++f) {
    const auto &face = m->face(f);
    for (int k = 0; k < 3; k++) out[f.value() * 3 + k] = face[k].value();
  }
}

// How many components attribute `id` has, 0 where the mesh has none by that id.
int64_t lyra_draco_components(void *mesh, int64_t id) {
  auto *m = static_cast<draco::Mesh *>(mesh);
  const draco::PointAttribute *a = m->GetAttributeByUniqueId(static_cast<uint32_t>(id));
  return a == nullptr ? 0 : a->num_components();
}

// Attribute `id` as floats, point by point, into `out` (points × components of them); integers
// scaled to 0–1 where `normalize` says glTF reads them so. False where it cannot be converted.
bool lyra_draco_attribute(void *mesh, int64_t id, bool normalize, float *out) {
  auto *m = static_cast<draco::Mesh *>(mesh);
  const draco::PointAttribute *a = m->GetAttributeByUniqueId(static_cast<uint32_t>(id));
  if (a == nullptr) return false;
  int n = a->num_components();
  bool scale = normalize && !a->normalized() && a->data_type() != draco::DT_FLOAT32 &&
               a->data_type() != draco::DT_FLOAT64;
  for (draco::PointIndex p(0); p < m->num_points(); ++p) {
    draco::AttributeValueIndex i = a->mapped_index(p);
    float *at = out + static_cast<size_t>(p.value()) * n;
    bool ok = scale ? integral_normalized(a, i, at) : a->ConvertValue<float>(i, at);
    if (!ok) return false;
  }
  return true;
}

}  // extern "C"
