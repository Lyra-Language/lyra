#version 450
#extension GL_GOOGLE_include_directive : require
// The whole target as one quad, for a pass over a texture (the blur).
#include "instance.glsl"

layout(location = 0) out vec2 uv_out;

void main() {
  vec2 c = corner_of(gl_VertexIndex);
  gl_Position = vec4(c.x * 2.0 - 1.0, 1.0 - c.y * 2.0, 0.0, 1.0);
  uv_out = c;
}
