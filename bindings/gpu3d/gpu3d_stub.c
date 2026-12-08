// `bindings.gpu3d` where its renderer is not built (no SDL3): `lyra_gpu3d_create` answers NULL,
// and a viewer says there is no GPU.
#include <stdbool.h>
#include <stdint.h>

void *lyra_gpu3d_create(void *window) { (void)window; return 0; }
void lyra_gpu3d_destroy(void *g) { (void)g; }
int64_t lyra_gpu3d_mesh(void *g, const float *v, int64_t vc, const uint32_t *i, int64_t ic) {
  (void)g; (void)v; (void)vc; (void)i; (void)ic;
  return -1;
}
bool lyra_gpu3d_release_mesh(void *g, int64_t id) { (void)g; (void)id; return false; }
bool lyra_gpu3d_update_mesh(void *g, int64_t id, const float *v, int64_t vc) {
  (void)g; (void)id; (void)v; (void)vc;
  return false;
}
int64_t lyra_gpu3d_texture(void *g, int64_t w, int64_t h, const uint8_t *rgba, int64_t mag, int64_t min,
                           int64_t ws, int64_t wt) {
  (void)g; (void)w; (void)h; (void)rgba; (void)mag; (void)min; (void)ws; (void)wt;
  return -1;
}
bool lyra_gpu3d_release_texture(void *g, int64_t id) { (void)g; (void)id; return false; }
bool lyra_gpu3d_environment(void *g, const float *rgb, int64_t w, int64_t h) {
  (void)g; (void)rgb; (void)w; (void)h;
  return false;
}
bool lyra_gpu3d_frame(void *g, const float *clear, const float *camera, const float *lights, const float *draws,
                      const int64_t *ints, int64_t count, const float *joints, int64_t joint_count,
                      const float *instances, int64_t instance_count) {
  (void)g; (void)clear; (void)camera; (void)lights; (void)draws; (void)ints; (void)count; (void)joints; (void)joint_count;
  (void)instances; (void)instance_count;
  return false;
}
void lyra_gpu3d_exposure(void *g, float stops) { (void)g; (void)stops; }
float lyra_gpu3d_environment_stops(void *g) { (void)g; return 0.0f; }
bool lyra_gpu3d_environment_cube(void *g, const float *faces, int64_t size, int64_t levels,
                                 const float *coefficients, const float *rotation, float intensity) {
    (void)g, (void)faces, (void)size, (void)levels, (void)coefficients, (void)rotation, (void)intensity;
    return false;
}
void lyra_gpu3d_keep_frames(void *g, bool keep) { (void)g; (void)keep; }
bool lyra_gpu3d_read(void *g, uint32_t *out, int64_t cap, int64_t *w, int64_t *h) {
  (void)g; (void)out; (void)cap; (void)w; (void)h;
  return false;
}
const char *lyra_gpu3d_driver(void *g) { (void)g; return ""; }
