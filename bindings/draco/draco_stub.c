// `bindings.draco` where Draco is not installed: `lyra_draco_decode` answers NULL, so a
// Draco-compressed model is refused as not decoding, and every program still links.
#include <stdbool.h>
#include <stdint.h>

void *lyra_draco_decode(const uint8_t *bytes, int64_t size) { (void)bytes; (void)size; return 0; }
void lyra_draco_free(void *mesh) { (void)mesh; }
int64_t lyra_draco_points(void *mesh) { (void)mesh; return 0; }
int64_t lyra_draco_faces(void *mesh) { (void)mesh; return 0; }
void lyra_draco_indices(void *mesh, uint32_t *out) { (void)mesh; (void)out; }
int64_t lyra_draco_components(void *mesh, int64_t id) { (void)mesh; (void)id; return 0; }
bool lyra_draco_attribute(void *mesh, int64_t id, bool normalize, float *out) {
  (void)mesh; (void)id; (void)normalize; (void)out;
  return false;
}
