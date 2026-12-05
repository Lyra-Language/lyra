// `bindings.gpu`'s window off macOS, beside gpu.c: window.m's answers where there is no AppKit.
// Nothing to pin (no Metal layer stretching a frame), no see-through window or backdrop blur
// asked of the system, and no precise-scroll notice — what the stub answers too.
#include <stdbool.h>
#include <stdint.h>

void lyra_gpu_pin_contents(void *window) { (void)window; }
bool lyra_gpu_pinned_state(void *window) { (void)window; return false; }
void lyra_gpu_watch_scrolls(void) {}
bool lyra_gpu_scroll_precise(void) { return false; }
bool lyra_gpu_scroll_touching(void) { return false; }
bool lyra_gpu_set_see_through(void *window, bool on) { (void)window; (void)on; return false; }
bool lyra_gpu_see_through_state(void *window) { (void)window; return false; }
bool lyra_gpu_set_backdrop_blur(void *window, int32_t radius) { (void)window; (void)radius; return false; }
int32_t lyra_gpu_backdrop_state(void *window) { (void)window; return -1; }
bool lyra_gpu_set_backdrop_regions(void *window, const float *regions, int32_t count) {
    (void)window; (void)regions; (void)count;
    return false;
}
int32_t lyra_gpu_backdrop_regions_state(void *window) { (void)window; return -1; }
