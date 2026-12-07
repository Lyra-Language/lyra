#version 450
// Bloom, down: a level of the glow at half the size of the one before, each pixel thirteen
// taps of it weighted as a 4×4 box and its corners (Jimenez's filter, as Call of Duty's and
// Unreal's bloom take it), so the chain blurs without shimmering.
layout(set = 2, binding = 0) uniform sampler2D source;
// (1 over the source's width, 1 over its height, 1 over this level's width, 1 over its height).
layout(std140, set = 3, binding = 0) uniform Level { vec4 texel; } l;

layout(location = 0) in vec2 v_ndc;
layout(location = 0) out vec4 out_color;

void main() {
  vec2 uv = gl_FragCoord.xy * l.texel.zw;
  vec2 t = l.texel.xy;
  vec3 a = texture(source, uv + t * vec2(-2.0, -2.0)).rgb;
  vec3 b = texture(source, uv + t * vec2(0.0, -2.0)).rgb;
  vec3 c = texture(source, uv + t * vec2(2.0, -2.0)).rgb;
  vec3 d = texture(source, uv + t * vec2(-2.0, 0.0)).rgb;
  vec3 e = texture(source, uv).rgb;
  vec3 f = texture(source, uv + t * vec2(2.0, 0.0)).rgb;
  vec3 g = texture(source, uv + t * vec2(-2.0, 2.0)).rgb;
  vec3 h = texture(source, uv + t * vec2(0.0, 2.0)).rgb;
  vec3 i = texture(source, uv + t * vec2(2.0, 2.0)).rgb;
  vec3 j = texture(source, uv + t * vec2(-1.0, -1.0)).rgb;
  vec3 k = texture(source, uv + t * vec2(1.0, -1.0)).rgb;
  vec3 m = texture(source, uv + t * vec2(-1.0, 1.0)).rgb;
  vec3 n = texture(source, uv + t * vec2(1.0, 1.0)).rgb;
  vec3 sum = e * 0.125 + (a + c + g + i) * 0.03125 + (b + d + f + h) * 0.0625 + (j + k + m + n) * 0.125;
  out_color = vec4(sum, 1.0);
}
