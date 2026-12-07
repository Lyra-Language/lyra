#version 450
#extension GL_GOOGLE_include_directive : require
// The environment behind a model lit by it: each pixel's direction from the camera, read from
// the prefiltered map a little blurred, tone mapped as mesh.frag tone maps.
#include "environment.glsl"

layout(set = 2, binding = 0) uniform sampler2D env_map;
// The camera's view, and (1 over the projection's x scale, 1 over its y scale, the level read,
// the exposure).
layout(std140, set = 3, binding = 0) uniform Sky { mat4 view; vec4 info; } s;

layout(location = 0) in vec2 v_ndc;
layout(location = 0) out vec4 out_color;
// The environment gives no glow (mesh.frag's second target).
layout(location = 1) out vec4 out_glow;

void main() {
  vec3 eye = vec3(v_ndc.x * s.info.x, v_ndc.y * s.info.y, -1.0);
  vec3 d = normalize(transpose(mat3(s.view)) * eye);
  vec3 color = textureLod(env_map, equirect(d), s.info.z).rgb * s.info.w;
  float lum = dot(color, vec3(0.2126, 0.7152, 0.0722));
  color *= (1.0 + lum / 2.25) / (1.0 + lum);
  out_color = vec4(pow(clamp(color, 0.0, 1.0), vec3(1.0 / 2.2)), 1.0);
  out_glow = vec4(0.0);
}
