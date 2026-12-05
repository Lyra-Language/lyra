#version 450
#extension GL_GOOGLE_include_directive : require
// An op's quad, in the window's pixels: instance `first + gl_InstanceIndex` of the frame's
// buffer. The bindings are SDL_GPU's for SPIR-V: a vertex shader's storage buffers in set 0,
// its uniforms in set 1.
#include "instance.glsl"

layout(std430, set = 0, binding = 0) readonly buffer Instances { Instance ins[]; };
layout(std140, set = 1, binding = 0) uniform Frame { vec2 size; float first; float pad; } f;

layout(location = 0) out vec2 p_out;
layout(location = 1) flat out uint i_out;

void main() {
  uint i = uint(f.first) + uint(gl_InstanceIndex);
  vec4 q = ins[i].quad;
  vec2 p = q.xy + corner_of(gl_VertexIndex) * q.zw;
  gl_Position = vec4(p.x / f.size.x * 2.0 - 1.0, 1.0 - p.y / f.size.y * 2.0, 0.0, 1.0);
  p_out = p;
  i_out = i;
}
