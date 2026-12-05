#version 450
#extension GL_GOOGLE_include_directive : require
// What an op covers of a pixel, from its shape's signed distance (per-corner radii, a
// one-pixel soft edge), so a rounded corner, a border, a clip and a shadow are exact at any
// scale; a shadow is the analytic Gaussian of a rounded box (Evan Wallace's erf method). The
// bindings are SDL_GPU's for SPIR-V: a fragment shader's samplers, then its storage buffers,
// in set 2. The instance is read in place (`N`), never copied: it is 320 bytes.
#include "instance.glsl"

layout(set = 2, binding = 0) uniform sampler2D tex;
layout(std430, set = 2, binding = 1) readonly buffer Instances { Instance ins[]; };

layout(location = 0) in vec2 p_in;
layout(location = 1) flat in uint i_in;
layout(location = 0) out vec4 out_color;

#define N ins[i_in]

// Signed distance to a rounded box: `r` is (top-left, top-right, bottom-right, bottom-left).
float sd_box(vec2 p, vec4 box, vec4 r) {
  vec2 h = box.zw * 0.5;
  vec2 c = box.xy + h;
  vec2 d = p - c;
  float rad = d.x > 0.0 ? (d.y > 0.0 ? r.z : r.y) : (d.y > 0.0 ? r.w : r.x);
  rad = min(rad, min(h.x, h.y));
  vec2 q = abs(d) - h + rad;
  return min(max(q.x, q.y), 0.0) + length(max(q, 0.0)) - rad;
}

float cover(vec2 p, vec4 box, vec4 r) { return clamp(0.5 - sd_box(p, box, r), 0.0, 1.0); }

vec2 erf2(vec2 x) {
  vec2 s = sign(x), a = abs(x);
  x = 1.0 + (0.278393 + (0.230389 + 0.078108 * (a * a)) * a) * a;
  x *= x;
  return s - s / (x * x);
}

float gauss(float x, float s) { return exp(-(x * x) / (2.0 * s * s)) / (2.5066283 * s); }

float shadow_x(float x, float y, float s, float corner, vec2 h) {
  float delta = min(h.y - corner - abs(y), 0.0);
  float curved = h.x - corner + sqrt(max(0.0, corner * corner - delta * delta));
  vec2 integral = 0.5 + 0.5 * erf2((x + vec2(-curved, curved)) * (0.70710678 / s));
  return integral.y - integral.x;
}

// How much of a rounded box blurred by a Gaussian of deviation `s` covers `p`.
float shadow(vec2 p, vec4 box, vec4 r, float s) {
  if (s < 0.01) return cover(p, box, r);
  vec2 h = box.zw * 0.5;
  vec2 d = p - (box.xy + h);
  float corner = d.x > 0.0 ? (d.y > 0.0 ? r.z : r.y) : (d.y > 0.0 ? r.w : r.x);
  corner = min(corner, min(h.x, h.y));
  float lo = d.y - h.y, hi = d.y + h.y;
  float start = clamp(-3.0 * s, lo, hi), end = clamp(3.0 * s, lo, hi);
  float step = (end - start) / 4.0;
  float y = start + step * 0.5;
  float v = 0.0;
  for (int k = 0; k < 4; k++) {
    v += shadow_x(d.x, d.y - y, s, corner, h) * gauss(y, s) * step;
    y += step;
  }
  return v;
}

vec4 gradient(vec2 p) {
  vec4 box = N.shape;
  vec2 c = box.xy + box.zw * 0.5;
  float t;
  if (N.extra.x < 0.5) {
    float a = N.extra.y;
    vec2 dir = vec2(sin(a), -cos(a));
    float len = abs(box.z * dir.x) + abs(box.w * dir.y);
    t = len <= 0.0 ? 0.0 : dot(p - c, dir) / len + 0.5;
  } else {
    vec2 h = max(box.zw * 0.5, vec2(0.0001));
    vec2 u = p - c;
    t = N.extra.y > 0.5 ? length(u) / length(h) : length(u / (h * 1.4142135));
  }
  int count = int(N.extra.z);
  float at[8] = float[8](N.at0.x, N.at0.y, N.at0.z, N.at0.w, N.at1.x, N.at1.y, N.at1.z, N.at1.w);
  if (t <= at[0]) return N.stops[0];
  for (int k = 1; k < count; k++) {
    if (t <= at[k]) {
      float span = at[k] - at[k - 1];
      float f = span <= 0.0 ? 1.0 : (t - at[k - 1]) / span;
      vec4 a0 = vec4(N.stops[k - 1].rgb * N.stops[k - 1].a, N.stops[k - 1].a);
      vec4 a1 = vec4(N.stops[k].rgb * N.stops[k].a, N.stops[k].a);
      vec4 m = mix(a0, a1, f);
      return m.a > 0.0 ? vec4(m.rgb / m.a, m.a) : vec4(0.0);
    }
  }
  return N.stops[count - 1];
}

void main() {
  vec2 p = p_in;
  int kind = int(N.params.x);
  vec4 c;
  float a;
  float clip = N.clip.z > 0.0 ? cover(p, N.clip, N.clip_radii) : 1.0;
  if (kind == 0) {
    c = N.color;
    a = cover(p, N.shape, N.radii);
  } else if (kind == 1) {
    vec2 f = (p - N.quad.xy) / N.quad.zw;
    vec2 uv = mix(N.uv.xy, N.uv.zw, f);
    c = texture(tex, uv) * N.color;
    a = 1.0;
  } else if (kind == 2) {
    float w = N.params.y;
    vec4 inner = vec4(N.shape.xy + w, N.shape.zw - 2.0 * w);
    c = N.color;
    a = cover(p, N.shape, N.radii)
      - (inner.z > 0.0 && inner.w > 0.0 ? cover(p, inner, max(N.radii - w, 0.0)) : 0.0);
  } else if (kind == 3) {
    c = N.color;
    a = shadow(p, N.shape, N.radii, N.params.z) * (1.0 - cover(p, N.uv, N.extra));
  } else if (kind == 4) {
    c = N.color;
    a = cover(p, N.uv, N.extra) * (1.0 - shadow(p, N.shape, N.radii, N.params.z));
  } else if (kind == 5) {
    c = gradient(p);
    a = cover(p, N.shape, N.radii);
  } else if (kind == 6) {
    vec2 f = (p - N.quad.xy) / N.quad.zw;
    vec2 uv = mix(N.uv.xy, N.uv.zw, f);
    out_color = texture(tex, uv) * clip;
    return;
  } else {
    vec2 uv = p / N.extra.zw;
    out_color = texture(tex, uv) * (cover(p, N.shape, N.radii) * clip);
    return;
  }
  a *= c.a * clip;
  out_color = vec4(c.rgb * a, a);
}
