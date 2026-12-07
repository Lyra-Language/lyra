// An environment map's equirectangular mapping, which every shader reading one shares: a
// direction's longitude across (-Z at the middle, +X a quarter to its right) and its latitude
// down (up at the top row), and back.
const float ENV_PI = 3.14159265;

vec2 equirect(vec3 d) {
  return vec2(0.5 + atan(d.x, -d.z) / (2.0 * ENV_PI), acos(clamp(d.y, -1.0, 1.0)) / ENV_PI);
}

vec3 direction_of(vec2 uv) {
  float phi = (uv.x - 0.5) * 2.0 * ENV_PI;
  float theta = uv.y * ENV_PI;
  return vec3(sin(theta) * sin(phi), cos(theta), -sin(theta) * cos(phi));
}

// The texture coordinates of a pixel a full-screen triangle covers, from its place on the screen
// (y up) — a texture's rows run down.
vec2 screen_uv(vec2 ndc) { return vec2(ndc.x * 0.5 + 0.5, 0.5 - ndc.y * 0.5); }
