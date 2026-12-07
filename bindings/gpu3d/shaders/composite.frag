#version 450
// The frame with its bloom: the glow, blurred down and up the chain, added to the drawn frame's
// light and encoded again. A pixel no glow reaches is copied as it was, bit for bit.
layout(set = 2, binding = 0) uniform sampler2D scene;
layout(set = 2, binding = 1) uniform sampler2D bloom;
// (1 over the frame's width, 1 over its height, the bloom's strength, 0).
layout(std140, set = 3, binding = 0) uniform Composite { vec4 info; } c;

layout(location = 0) in vec2 v_ndc;
layout(location = 0) out vec4 out_color;

void main() {
  vec4 drawn = texelFetch(scene, ivec2(gl_FragCoord.xy), 0);
  vec3 glow = texture(bloom, gl_FragCoord.xy * c.info.xy).rgb * c.info.z;
  if (max(glow.r, max(glow.g, glow.b)) < 0.5 / 255.0) {
    out_color = drawn;
    return;
  }
  vec3 light = pow(drawn.rgb, vec3(2.2)) + glow;
  out_color = vec4(pow(clamp(light, 0.0, 1.0), vec3(1.0 / 2.2)), drawn.a);
}
