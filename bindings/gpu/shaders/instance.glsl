// One op as the quad shaders read it: 20 vec4s, the layout `ui.gpu`'s `instance` writes and
// gpu.c's FLOATS_PER_INSTANCE counts.
struct Instance {
  vec4 quad, shape, radii, color, color2, params, uv, extra, clip, clip_radii, at0, at1;
  vec4 stops[8];
};

// Six vertices a quad, two triangles: which corner of the unit square vertex `v` is.
vec2 corner_of(int v) {
  return vec2((v == 1 || v == 2 || v == 4) ? 1.0 : 0.0, (v == 2 || v == 4 || v == 5) ? 1.0 : 0.0);
}
