#version 450
// One direction of a Gaussian, deviation `sigma` texels, taps a texel apart. The bindings are
// SDL_GPU's for SPIR-V: a fragment shader's samplers in set 2, its uniforms in set 3.
layout(set = 2, binding = 0) uniform sampler2D tex;
layout(std140, set = 3, binding = 0) uniform Blur { vec2 dir; float sigma; float pad; } b;

layout(location = 0) in vec2 uv_in;
layout(location = 0) out vec4 out_color;

void main() {
  vec2 texel = 1.0 / vec2(textureSize(tex, 0));
  if (b.sigma < 0.01) {
    out_color = texture(tex, uv_in);
    return;
  }
  int r = min(int(ceil(3.0 * b.sigma)), 48);
  vec4 sum = vec4(0.0);
  float total = 0.0;
  for (int k = -r; k <= r; k++) {
    float w = exp(-float(k * k) / (2.0 * b.sigma * b.sigma));
    sum += texture(tex, uv_in + b.dir * texel * float(k)) * w;
    total += w;
  }
  out_color = sum / total;
}
