#version 450
// Bloom, up: the smaller level read through a 3×3 tent and added (by the pipeline's blending)
// onto the level the size above it, so each level carries every smaller one, blurred wider.
layout(set = 2, binding = 0) uniform sampler2D source;
// (1 over the source's width, 1 over its height, 1 over this level's width, 1 over its height).
layout(std140, set = 3, binding = 0) uniform Level { vec4 texel; } l;

layout(location = 0) in vec2 v_ndc;
layout(location = 0) out vec4 out_color;

void main() {
  vec2 uv = gl_FragCoord.xy * l.texel.zw;
  vec2 t = l.texel.xy;
  vec3 sum = texture(source, uv).rgb * 4.0;
  sum += (texture(source, uv + vec2(t.x, 0.0)).rgb + texture(source, uv - vec2(t.x, 0.0)).rgb +
          texture(source, uv + vec2(0.0, t.y)).rgb + texture(source, uv - vec2(0.0, t.y)).rgb) * 2.0;
  sum += texture(source, uv + t).rgb + texture(source, uv - t).rgb +
         texture(source, uv + vec2(t.x, -t.y)).rgb + texture(source, uv + vec2(-t.x, t.y)).rgb;
  out_color = vec4(sum / 16.0, 1.0);
}
