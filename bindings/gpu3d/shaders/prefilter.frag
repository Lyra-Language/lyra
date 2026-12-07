#version 450
#extension GL_GOOGLE_include_directive : require
// One level of an environment map prefiltered for GGX specular at a roughness (Karis's split
// sum): each direction the average of the light about it, weighed by the lobe and importance
// sampled, each sample read from the source's mip level matching the solid angle it stands for
// (Karis's filtered importance sampling), which keeps a bright lamp from speckling it.
#include "environment.glsl"

layout(set = 2, binding = 0) uniform sampler2D source;
// (roughness, the source's width, its height, 0).
layout(std140, set = 3, binding = 0) uniform Prefilter { vec4 info; } p;

layout(location = 0) in vec2 v_ndc;
layout(location = 0) out vec4 out_color;

const uint COUNT = 128u;

vec2 hammersley(uint i) {
  return vec2(float(i) / float(COUNT), float(bitfieldReverse(i)) * 2.3283064365386963e-10);
}

void main() {
  vec2 uv = screen_uv(v_ndc);
  float rough = p.info.x;
  if (rough < 0.001) {
    out_color = vec4(textureLod(source, uv, 0.0).rgb, 1.0);
    return;
  }
  vec3 n = direction_of(uv);
  vec3 up = abs(n.y) < 0.999 ? vec3(0.0, 1.0, 0.0) : vec3(1.0, 0.0, 0.0);
  vec3 t = normalize(cross(up, n));
  vec3 b = cross(n, t);
  float a = rough * rough;
  float a2 = a * a;
  // The solid angle a source texel stands for, on average over the sphere.
  float texel = 4.0 * ENV_PI / (p.info.y * p.info.z);
  vec3 sum = vec3(0.0);
  float weight = 0.0;
  for (uint i = 0u; i < COUNT; i++) {
    vec2 xi = hammersley(i);
    float phi = 2.0 * ENV_PI * xi.x;
    float ct = sqrt((1.0 - xi.y) / (1.0 + (a2 - 1.0) * xi.y));
    float st = sqrt(1.0 - ct * ct);
    vec3 h = t * (st * cos(phi)) + b * (st * sin(phi)) + n * ct;
    vec3 l = 2.0 * dot(n, h) * h - n;
    float nl = dot(n, l);
    if (nl <= 0.0) continue;
    // The view along the normal: the pdf of `l` is D(h)/4.
    float d = ct * ct * (a2 - 1.0) + 1.0;
    float pdf = a2 / (ENV_PI * d * d) / 4.0;
    float lod = 0.5 * log2(1.0 / (float(COUNT) * pdf * texel)) + 1.0;
    sum += textureLod(source, equirect(l), max(lod, 0.0)).rgb * nl;
    weight += nl;
  }
  out_color = vec4(sum / max(weight, 1e-4), 1.0);
}
