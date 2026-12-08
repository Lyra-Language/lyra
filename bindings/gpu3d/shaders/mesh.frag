#version 450
#extension GL_GOOGLE_include_directive : require
// Metallic-roughness shading under a key and a fill light, with a sky-to-ground ambient the
// occlusion map darkens, a clearcoat layer and refraction through a volume — the lighting of
// lyra/examples/raylib/gltf_viewer.lyra, whose frames this is compared against — or, asked, under
// the file's own KHR_lights_punctual lights alone (`Lights`), or under an environment map
// (image-based lighting: `env_map` and its spherical harmonics, with the file's lights). The KHR_materials extensions a
// material may add — specular, sheen, anisotropy, iridescence, diffuse transmission, and the
// clearcoat, transmission and thickness textures — shade through `shade_ext` only where its
// flags ask (8 and up), so a material without them is drawn as it always was. SDL_GPU's
// bindings for SPIR-V: a fragment shader's samplers in set 2, its uniforms in set 3.
#include "environment.glsl"

layout(set = 2, binding = 0) uniform sampler2D base_map;
layout(set = 2, binding = 1) uniform sampler2D metal_rough_map;
layout(set = 2, binding = 2) uniform sampler2D normal_map;
layout(set = 2, binding = 3) uniform sampler2D occlusion_map;
layout(set = 2, binding = 4) uniform sampler2D emissive_map;
// The extensions' textures, as many as a draw binds (at most nine): each extension slot names
// the unit its texture is in, -1 for none.
layout(set = 2, binding = 5) uniform sampler2D unit0;
layout(set = 2, binding = 6) uniform sampler2D unit1;
layout(set = 2, binding = 7) uniform sampler2D unit2;
layout(set = 2, binding = 8) uniform sampler2D unit3;
layout(set = 2, binding = 9) uniform sampler2D unit4;
layout(set = 2, binding = 10) uniform sampler2D unit5;
layout(set = 2, binding = 11) uniform sampler2D unit6;
layout(set = 2, binding = 12) uniform sampler2D unit7;
layout(set = 2, binding = 13) uniform sampler2D unit8;
// The frame as the opaque draws left it, mipmapped: what a transmissive draw refracts.
layout(set = 2, binding = 14) uniform sampler2D behind_map;
// The environment, equirectangular, prefiltered for GGX: level k for roughness k / (levels - 1).
layout(set = 2, binding = 15) uniform sampler2D env_map;

// Each texture slot is two vec4s: (uv set, offset x, offset y, rotation), (scale x, scale y,
// strength, unused) — base, metallic-roughness, normal, occlusion, emissive in that order.
// `params` is (metallic, roughness, alpha mode 0/1/2 opaque/mask/blend, alpha cutoff);
// `extra` (transmission, clearcoat, clearcoat roughness, flags: 1 flat, 2 unlit, 4 refracting
// `behind_map`); `volume` (thickness in the world's units, index of refraction, attenuation
// distance, 0 for none, dispersion), `attenuation` its colour. `ext_slots` are the extensions' texture
// slots as `slots` are, but for the second vec4's w, the unit the texture is bound to (-1 for
// none) — transmission, thickness, clearcoat, clearcoat roughness, clearcoat normal, sheen
// colour, sheen roughness, specular, specular colour, anisotropy, iridescence, iridescence
// thickness, diffuse transmission, diffuse transmission colour. `sheen` (colour, roughness);
// `specular` (colour, strength); `dielectric` (F0 by the index of refraction, anisotropy
// strength, its rotation, 0); `film` (iridescence, its index of refraction, its least and most
// thickness in nm); `diffuse_transmission` (colour, factor); `scatter` (the multi-scatter colour, 0).
layout(std140, set = 3, binding = 0) uniform Material {
  vec4 base_color;
  vec4 slots[10];
  vec4 params;
  vec4 emissive;
  vec4 extra;
  vec4 volume;
  vec4 attenuation;
  vec4 ext_slots[28];
  vec4 sheen;
  vec4 specular;
  vec4 dielectric;
  vec4 film;
  vec4 diffuse_transmission;
  vec4 scatter;
  vec4 eye;
} m;

// The flags (`extra.w`) past 1 flat, 2 unlit and 4 refracting: which extensions shade.
const int SPECULAR = 8;
const int SHEEN = 16;
const int ANISOTROPY = 32;
const int IRIDESCENCE = 64;
const int DIFFUSE_TRANSMISSION = 128;
const int SCATTER = 256;
const int SPEC_GLOSS = 512;
const int EXTENDED = SPECULAR | SHEEN | ANISOTROPY | IRIDESCENCE | DIFFUSE_TRANSMISSION;

// The extension slots, as `ext_slots` orders them.
const int TRANSMISSION_SLOT = 0;
const int THICKNESS_SLOT = 1;
const int CLEARCOAT_SLOT = 2;
const int CLEARCOAT_ROUGHNESS_SLOT = 3;
const int CLEARCOAT_NORMAL_SLOT = 4;
const int SHEEN_COLOR_SLOT = 5;
const int SHEEN_ROUGHNESS_SLOT = 6;
const int SPECULAR_SLOT = 7;
const int SPECULAR_COLOR_SLOT = 8;
const int ANISOTROPY_SLOT = 9;
const int IRIDESCENCE_SLOT = 10;
const int IRIDESCENCE_THICKNESS_SLOT = 11;
const int DIFFUSE_TRANSMISSION_SLOT = 12;
const int DIFFUSE_TRANSMISSION_COLOR_SLOT = 13;

// The file's lights, placed in the world the frame is drawn in: `info.x` how many (at most
// MAX_LIGHTS), `info.y` 1 to light by them alone (no key, fill or sky), 0 to ignore them;
// `info.z` 1 to light by the environment (and them), `info.w` its levels. Each
// light: position (xyz) and range (w, 0 for none); the direction it shines (xyz) and its kind
// (w: 0 directional, 1 point, 2 spot); its colour times its intensity; the cosines of its outer
// and inner cones (a spot's). `sh` is the environment's light on a surface facing each way, as
// nine spherical harmonics (Ramamoorthi and Hanrahan's), each convolved with the cosine and
// over pi: evaluated at a normal, what a white Lambertian surface facing it reflects.
#define MAX_LIGHTS 8
layout(std140, set = 3, binding = 1) uniform Lights {
  vec4 info;
  vec4 position[MAX_LIGHTS];
  vec4 direction[MAX_LIGHTS];
  vec4 color[MAX_LIGHTS];
  vec4 cone[MAX_LIGHTS];
  vec4 sh[9];
} lights;

// The projection times the view, and (width, height, behind_map's levels, the environment's
// exposure: what its light is multiplied by).
layout(std140, set = 3, binding = 2) uniform Frame {
  mat4 view_projection;
  vec4 size;
} frame;

layout(location = 0) in vec3 v_position;
layout(location = 1) in vec3 v_normal;
layout(location = 2) in vec2 v_uv0;
layout(location = 3) in vec2 v_uv1;
layout(location = 4) in vec4 v_color;
// The file's tangent in the world and the bitangent's sign; all zero where it gives none.
layout(location = 5) in vec4 v_tangent;
layout(location = 0) out vec4 out_color;
// The glow: the light an emissive surface gives past what the screen can show (its emission
// over 1, by its brightest channel, hue kept), for gpu3d.c's bloom to spread round it.
layout(location = 1) out vec4 out_glow;

const float PI = ENV_PI;
const vec3 KEY_DIR = vec3(-0.45, 0.8, 0.55);
const vec3 KEY_COLOR = vec3(2.6, 2.55, 2.45);
const vec3 FILL_DIR = vec3(0.6, 0.25, -0.6);
const vec3 FILL_COLOR = vec3(0.45, 0.5, 0.6);
const vec3 SKY = vec3(0.55, 0.58, 0.66);
const vec3 GROUND = vec3(0.2, 0.18, 0.16);

vec2 slot_uv(int slot) {
  vec4 a = m.slots[slot * 2];
  vec4 b = m.slots[slot * 2 + 1];
  vec2 uv = a.x > 0.5 ? v_uv1 : v_uv0;
  float r = a.w;
  vec2 s = uv * b.xy;
  return vec2(cos(r) * s.x + sin(r) * s.y, cos(r) * s.y - sin(r) * s.x) + a.yz;
}

// Extension slot `slot`'s texture unit, -1 for none.
int ext_unit(int slot) { return int(floor(m.ext_slots[slot * 2 + 1].w + 0.5)); }

vec2 ext_uv(int slot) {
  vec4 a = m.ext_slots[slot * 2];
  vec4 b = m.ext_slots[slot * 2 + 1];
  vec2 uv = a.x > 0.5 ? v_uv1 : v_uv0;
  float r = a.w;
  vec2 s = uv * b.xy;
  return vec2(cos(r) * s.x + sin(r) * s.y, cos(r) * s.y - sin(r) * s.x) + a.yz;
}

// Extension slot `slot`'s texel, white where it has no texture (a factor kept as it is).
vec4 ext_texel(int slot) {
  vec2 uv = ext_uv(slot);
  switch (ext_unit(slot)) {
    case 0: return texture(unit0, uv);
    case 1: return texture(unit1, uv);
    case 2: return texture(unit2, uv);
    case 3: return texture(unit3, uv);
    case 4: return texture(unit4, uv);
    case 5: return texture(unit5, uv);
    case 6: return texture(unit6, uv);
    case 7: return texture(unit7, uv);
    case 8: return texture(unit8, uv);
    default: return vec4(1.0);
  }
}

// The tangent frame rebuilt per pixel from the derivatives of the position and `uv`
// (Schüler's cotangent frame), for vertices without tangents; false where degenerate. Schüler
// leaves out the determinant the gradients are divided by, whose sign is which way the surface
// faces on screen — positive in GL, but Vulkan's and Metal's screen y runs down, which turned
// both axes round; its sign is put back. And the bitangent is the way v falls, not rises: glTF's
// v runs down the image while a normal map's green points up it (NormalTangentTest).
bool cotangent_frame(vec3 n, vec3 p, vec2 uv, out mat3 frame) {
  vec3 dp1 = dFdx(p);
  vec3 dp2 = dFdy(p);
  vec2 duv1 = dFdx(uv);
  vec2 duv2 = dFdy(uv);
  vec3 dp2perp = cross(dp2, n);
  vec3 dp1perp = cross(n, dp1);
  vec3 t = dp2perp * duv1.x + dp1perp * duv2.x;
  vec3 b = dp2perp * duv1.y + dp1perp * duv2.y;
  float len2 = max(dot(t, t), dot(b, b));
  frame = mat3(1.0);
  if (len2 < 1e-20) return false;
  float s = inversesqrt(len2) * (dot(n, cross(dp1, dp2)) < 0.0 ? -1.0 : 1.0);
  frame = mat3(t * s, -b * s, n);
  return true;
}

// The tangent frame the file's tangents give about `n` (the bitangent the normal's cross product
// with the tangent, times its sign, as glTF has it; a back face's both turned round, as its
// normal is), the tangent made square to `n`; false where the vertices have none.
bool vertex_frame(vec3 n, out mat3 frame) {
  frame = mat3(1.0);
  if (abs(v_tangent.w) < 0.5 || dot(v_tangent.xyz, v_tangent.xyz) < 1e-12) return false;
  vec3 t = normalize(v_tangent.xyz);
  vec3 b = cross(normalize(v_normal), t) * sign(v_tangent.w);
  if (!gl_FrontFacing) {
    t = -t;
    b = -b;
  }
  t = t - n * dot(n, t);
  if (dot(t, t) < 1e-12) return false;
  t = normalize(t);
  b = normalize(b - n * dot(n, b));
  frame = mat3(t, b, n);
  return true;
}

// The normal map's normal in the file's tangent frame where it has tangents and the map reads
// the first texture coordinates they were made for (`tangents`), else in the tangent frame
// rebuilt per pixel from the derivatives of the position and the map's UVs (Schüler's
// cotangent frame).
vec3 perturb_normal(vec3 n, vec3 p, vec2 uv, float strength, bool tangents) {
  vec3 t_n = texture(normal_map, uv).xyz * 2.0 - 1.0;
  t_n.xy *= strength;
  mat3 frame;
  if ((tangents && vertex_frame(n, frame)) || cotangent_frame(n, p, uv, frame)) {
    return normalize(frame * t_n);
  }
  return n;
}

float ggx(float nh, float a) {
  float a2 = a * a;
  float d = nh * nh * (a2 - 1.0) + 1.0;
  return a2 / (PI * d * d);
}

float smith(float nv, float nl, float r) {
  float k = (r + 1.0) * (r + 1.0) / 8.0;
  return nv / (nv * (1.0 - k) + k) * nl / (nl * (1.0 - k) + k);
}

vec3 fresnel(float c, vec3 f0) { return f0 + (1.0 - f0) * pow(1.0 - c, 5.0); }
vec3 sky(vec3 d) { return mix(GROUND, SKY, d.y * 0.5 + 0.5); }
vec3 sky_blurred(vec3 d, float rough) { return mix(sky(d), 0.5 * (SKY + GROUND), rough); }

// The environment's light, where the frame is lit by it (`x_env`, set in `main`): diffuse from
// its spherical harmonics, specular from its prefiltered level for the roughness.
bool x_env = false;

vec3 env_diffuse(vec3 n) {
  vec3 e = lights.sh[0].rgb * 0.282095
         + lights.sh[1].rgb * (0.488603 * n.y) + lights.sh[2].rgb * (0.488603 * n.z)
         + lights.sh[3].rgb * (0.488603 * n.x)
         + lights.sh[4].rgb * (1.092548 * n.x * n.y) + lights.sh[5].rgb * (1.092548 * n.y * n.z)
         + lights.sh[6].rgb * (0.315392 * (3.0 * n.z * n.z - 1.0))
         + lights.sh[7].rgb * (1.092548 * n.x * n.z) + lights.sh[8].rgb * (0.546274 * (n.x * n.x - n.y * n.y));
  return max(e, vec3(0.0)) * frame.size.w;
}

vec3 env_glossy(vec3 d, float rough) {
  return textureLod(env_map, equirect(d), rough * max(lights.info.w - 1.0, 0.0)).rgb * frame.size.w;
}

// The ambient light a surface facing `n` takes, and what it reflects along `d`: the sky's, or
// the environment's.
vec3 ambient_light(vec3 n) { return x_env ? env_diffuse(n) : sky(n); }
vec3 glossy_light(vec3 d, float rough) { return x_env ? env_glossy(d, rough) : sky_blurred(d, rough); }

vec3 env_brdf(vec3 f0, float rough, float nv) {
  vec4 r = rough * vec4(-1.0, -0.0275, -0.572, 0.022) + vec4(1.0, 0.0425, 1.04, -0.04);
  float a = min(r.x * r.x, exp2(-9.28 * nv)) * r.x + r.y;
  vec2 ab = vec2(-1.04, 1.04) * a + r.zw;
  return f0 * ab.x + ab.y;
}

vec3 shade(vec3 n, vec3 v, vec3 l, vec3 radiance, vec3 albedo, float metallic, float rough, vec3 f0,
           float diffuse) {
  vec3 h = normalize(v + l);
  float nl = max(dot(n, l), 0.0);
  float nv = max(dot(n, v), 1e-4);
  float nh = max(dot(n, h), 0.0);
  vec3 f = fresnel(max(dot(h, v), 0.0), f0);
  vec3 spec = ggx(nh, rough * rough) * smith(nv, nl, rough) * f / (4.0 * nv * max(nl, 1e-4));
  vec3 kd = (1.0 - f) * (1.0 - metallic) * diffuse;
  return (kd * albedo / PI + spec) * radiance * nl;
}

vec3 coat(vec3 n, vec3 v, vec3 l, vec3 radiance, float rough) {
  vec3 h = normalize(v + l);
  float nl = max(dot(n, l), 0.0);
  float nv = max(dot(n, v), 1e-4);
  float nh = max(dot(n, h), 0.0);
  vec3 f = fresnel(max(dot(h, v), 0.0), vec3(0.04));
  return ggx(nh, rough * rough) * smith(nv, nl, rough) * f / (4.0 * nv * max(nl, 1e-4)) * radiance * nl;
}

// What the extensions add, worked out once in `main` for `shade_ext` and the ambient light:
// the reflection at grazing angles (F90), sheen, the stretched highlight's directions, the thin
// film's reflection, and the light let through from behind.
vec3 x_f90 = vec3(1.0);
vec3 x_sheen = vec3(0.0);
float x_sheen_rough = 0.0;
float x_aniso = 0.0;
vec3 x_t = vec3(1.0, 0.0, 0.0);
vec3 x_b = vec3(0.0, 1.0, 0.0);
float x_film = 0.0;
vec3 x_film_f = vec3(0.0);
float x_dt = 0.0;
vec3 x_dt_color = vec3(1.0);
// The colour diffusely transmitted light comes back out with, where it scatters in a volume
// under the surface (`SCATTER`); black where it is lost inside.
vec3 x_dt_back = vec3(0.0);

float max3(vec3 c) { return max(c.r, max(c.g, c.b)); }

// What the sheen leaves of the layer under it: the glTF sample viewer's albedo scaling, with
// the Charlie lobe's mean reflectance (about 0.157) for its table.
float sheen_scale() { return 1.0 - max3(x_sheen) * 0.157; }

// `shade`, with the extensions `main` set up: F90 below 1 (specular), the thin film's Fresnel
// mixed in (iridescence), an anisotropic GGX lobe, a Charlie sheen lobe over the rest, and a
// Lambertian lobe lit from behind (diffuse transmission).
vec3 shade_ext(vec3 n, vec3 v, vec3 l, vec3 radiance, vec3 albedo, float metallic, float rough, vec3 f0,
               float diffuse) {
  vec3 h = normalize(v + l);
  float nl = max(dot(n, l), 0.0);
  float nv = max(dot(n, v), 1e-4);
  float nh = max(dot(n, h), 0.0);
  vec3 f = f0 + (x_f90 - f0) * pow(1.0 - max(dot(h, v), 0.0), 5.0);
  f = mix(f, x_film_f, x_film);
  vec3 spec;
  if (x_aniso > 0.0) {
    // The highlight stretched along the tangent: Kulla and Conty's anisotropic GGX, as the
    // sample viewer has it.
    float a = rough * rough;
    float at = mix(a, 1.0, x_aniso * x_aniso);
    float ab = a;
    float a2 = at * ab;
    vec3 d3 = vec3(ab * dot(x_t, h), at * dot(x_b, h), a2 * nh);
    float w2 = a2 / max(dot(d3, d3), 1e-12);
    float d = a2 * w2 * w2 / PI;
    float gv = nl * length(vec3(at * dot(x_t, v), ab * dot(x_b, v), nv));
    float gl = nv * length(vec3(at * dot(x_t, l), ab * dot(x_b, l), nl));
    spec = d * clamp(0.5 / max(gv + gl, 1e-6), 0.0, 1.0) * f;
  } else {
    spec = ggx(nh, rough * rough) * smith(nv, nl, rough) * f / (4.0 * nv * max(nl, 1e-4));
  }
  vec3 kd = (1.0 - f) * (1.0 - metallic) * diffuse;
  vec3 front = kd * (albedo * (1.0 - x_dt) + x_dt_back * x_dt) / PI + spec;
  if (max3(x_sheen) > 0.0) {
    float alpha = max(x_sheen_rough * x_sheen_rough, 1e-3);
    float inv = 1.0 / alpha;
    float d = (2.0 + inv) * pow(max(1.0 - nh * nh, 1e-6), inv * 0.5) / (2.0 * PI);
    float vis = 1.0 / max(4.0 * (nl + nv - nl * nv), 1e-4);
    front = front * sheen_scale() + x_sheen * d * vis;
  }
  vec3 out_light = front * radiance * nl;
  if (x_dt > 0.0) {
    // Light from the far side, through a thin surface: Lambertian, tinted by its colour.
    out_light += kd * x_dt * x_dt_color / PI * radiance * max(dot(-n, l), 0.0);
  }
  return out_light;
}

// The sky's (or the environment's) light with the extensions: `env_brdf` with F90 and the thin film, reflected about a
// normal the anisotropy bends, the sheen over it, and the sky behind let through.
vec3 ambient_ext(vec3 n, vec3 v, vec3 albedo, float metallic, float rough, vec3 f0, float diffuse) {
  float nv = max(dot(n, v), 1e-4);
  vec4 r = rough * vec4(-1.0, -0.0275, -0.572, 0.022) + vec4(1.0, 0.0425, 1.04, -0.04);
  float a = min(r.x * r.x, exp2(-9.28 * nv)) * r.x + r.y;
  vec2 ab = vec2(-1.04, 1.04) * a + r.zw;
  vec3 fa = mix(f0 * ab.x + x_f90 * ab.y, x_film_f, x_film);
  vec3 bent = n;
  if (x_aniso > 0.0) {
    bent = normalize(cross(cross(x_b, v), x_b));
    float k = pow(1.0 - x_aniso * (1.0 - rough), 4.0);
    bent = normalize(mix(bent, n, k));
  }
  vec3 kd = albedo * (1.0 - metallic) * (1.0 - fa) * diffuse;
  vec3 back = (1.0 - metallic) * (1.0 - fa) * diffuse * x_dt * x_dt_back;
  vec3 light = ambient_light(n) * (kd * (1.0 - x_dt) + back) + glossy_light(reflect(-v, bent), rough) * fa;
  if (x_dt > 0.0) light += ambient_light(-n) * (1.0 - metallic) * (1.0 - fa) * diffuse * x_dt * x_dt_color;
  if (max3(x_sheen) > 0.0) light = light * sheen_scale() + ambient_light(n) * x_sheen * 0.157;
  return light;
}

// The thin film's reflection (KHR_materials_iridescence): Belcour and Barla's model as the glTF
// sample viewer has it — the film of index `film_ior` and `thickness` nm over a base whose
// reflectance is `f0`, seen at `cos1` — its interference summed in XYZ and turned to RGB.
vec3 sensitivity(float opd, vec3 shift) {
  float phase = 2.0 * PI * opd * 1.0e-9;
  vec3 val = vec3(5.4856e-13, 4.4201e-13, 5.2481e-13);
  vec3 pos = vec3(1.6810e+06, 1.7953e+06, 2.2084e+06);
  vec3 var = vec3(4.3278e+09, 9.3046e+09, 6.6121e+09);
  vec3 xyz = val * sqrt(2.0 * PI * var) * cos(pos * phase + shift) * exp(-phase * phase * var);
  xyz.x += 9.7470e-14 * sqrt(2.0 * PI * 4.5282e+09) * cos(2.2399e+06 * phase + shift[0]) * exp(-4.5282e+09 * phase * phase);
  xyz /= 1.0685e-7;
  return mat3(3.2404542, -0.9692660, 0.0556434, -1.5371385, 1.8760108, -0.2040259, -0.4985314, 0.0415560, 1.0572252) * xyz;
}

float schlick1(float f0, float c) { return f0 + (1.0 - f0) * pow(1.0 - c, 5.0); }

vec3 iridescent(float film_ior, float cos1, float thickness, vec3 f0) {
  float ior = mix(1.0, film_ior, smoothstep(0.0, 0.03, thickness));
  float sin2 = (1.0 / ior) * (1.0 / ior) * (1.0 - cos1 * cos1);
  float cos2sq = 1.0 - sin2;
  if (cos2sq < 0.0) return vec3(1.0);
  float cos2 = sqrt(cos2sq);
  float r0 = (ior - 1.0) / (ior + 1.0);
  float r12 = schlick1(r0 * r0, cos1);
  float t121 = 1.0 - r12;
  float phi12 = ior < 1.0 ? PI : 0.0;
  float phi21 = PI - phi12;
  vec3 sq = sqrt(clamp(f0, 0.0, 0.9999));
  vec3 base_ior = (1.0 + sq) / (1.0 - sq);
  vec3 r1 = (base_ior - ior) / (base_ior + ior);
  r1 *= r1;
  vec3 r23 = r1 + (1.0 - r1) * pow(1.0 - cos2, 5.0);
  vec3 phi23 = vec3(base_ior.x < ior ? PI : 0.0, base_ior.y < ior ? PI : 0.0, base_ior.z < ior ? PI : 0.0);
  float opd = 2.0 * ior * thickness * cos2;
  vec3 phi = vec3(phi21) + phi23;
  vec3 r123 = clamp(r12 * r23, 1e-5, 0.9999);
  vec3 rr = sqrt(r123);
  vec3 rs = t121 * t121 * r23 / (1.0 - r123);
  vec3 total = r12 + rs;
  vec3 cm = rs - t121;
  for (int k = 1; k <= 2; k++) {
    cm *= rr;
    total += cm * 2.0 * sensitivity(float(k) * opd, float(k) * phi);
  }
  return max(total, vec3(0.0));
}

// File light `i` at `p`: the way to it, and the radiance it gives there — the glTF sample
// viewer's: a directional light's colour times its intensity, a point or spot light's over the
// distance squared, faded to nothing at its range, a spot's narrowed between its cones.
vec3 file_light(int i, vec3 p, out vec3 l) {
  vec4 pos = lights.position[i];
  vec4 dir = lights.direction[i];
  vec3 radiance = lights.color[i].rgb;
  if (dir.w < 0.5) {
    l = normalize(-dir.xyz);
    return radiance;
  }
  vec3 to = pos.xyz - p;
  float d2 = max(dot(to, to), 1e-8);
  l = to * inversesqrt(d2);
  float fall = 1.0 / d2;
  if (pos.w > 0.0) {
    float x = sqrt(d2) / pos.w;
    fall *= clamp(1.0 - x * x * x * x, 0.0, 1.0);
  }
  if (dir.w > 1.5) {
    float cd = dot(normalize(dir.xyz), -l);
    fall *= smoothstep(lights.cone[i].x, lights.cone[i].y, cd);
  }
  return radiance * fall;
}

// The light behind the surface along the view ray refracted by index `ior`, attenuated.
vec3 refracted_by(vec3 n, vec3 v, float rough, float thickness, float ior) {
  vec3 ray = normalize(refract(-v, n, 1.0 / ior)) * thickness;
  vec4 clip = frame.view_projection * vec4(v_position + ray, 1.0);
  vec2 uv = clip.xy / clip.w * 0.5 + 0.5;
  uv.y = 1.0 - uv.y;
  float lod = log2(frame.size.x) * rough * clamp(ior * 2.0 - 2.0, 0.0, 1.0);
  // The frame holds tone-mapped, encoded colour: decoded, it is added after tone mapping.
  vec3 behind = pow(textureLod(behind_map, uv, lod).rgb, vec3(2.2));
  vec3 through = vec3(1.0);
  if (m.volume.z > 0.0) through = pow(m.attenuation.rgb, vec3(length(ray) / m.volume.z));
  return behind * through;
}

// What reaches the eye through a transmissive surface at the pixel: the view ray refracted
// into the volume and carried through its thickness, where it leaves projected onto the frame
// the opaque draws made, sampled blurrier the rougher the surface (the glTF sample viewer's
// screen-space transmission), tinted by the base colour and the volume's attenuation. A
// dispersing volume (`volume.w`) bends each channel by its own index, spread about the
// material's as the sample viewer spreads it, so a channel is sampled where its own ray left.
vec3 refracted(vec3 n, vec3 v, vec3 albedo, float rough, float thickness) {
  float ior = max(m.volume.y, 1.0);
  if (m.volume.w <= 0.0 || thickness <= 0.0) return refracted_by(n, v, rough, thickness, ior) * albedo;
  float half_spread = (ior - 1.0) * 0.025 * m.volume.w;
  vec3 iors = vec3(ior - half_spread, ior, ior + half_spread);
  vec3 out_rgb;
  for (int c = 0; c < 3; c++) out_rgb[c] = refracted_by(n, v, rough, thickness, max(iors[c], 1.0))[c];
  return out_rgb * albedo;
}

void main() {
  vec4 texel = texture(base_map, slot_uv(0));
  // Only the texture is decoded from sRGB: the factor and vertex colours are already linear.
  vec4 base = vec4(pow(texel.rgb, vec3(2.2)), texel.a) * m.base_color * v_color;
  float mode = m.params.z;
  if (mode > 0.5 && mode < 1.5 && base.a < m.params.w) discard;
  int flags = int(m.extra.w + 0.5);
  out_glow = vec4(0.0);
  if ((flags & 2) != 0) {
    out_color = vec4(pow(clamp(base.rgb, 0.0, 1.0), vec3(1.0 / 2.2)), mode < 0.5 ? 1.0 : base.a);
    return;
  }
  vec3 albedo = base.rgb;
  vec3 mr = texture(metal_rough_map, slot_uv(1)).rgb;
  float rough = clamp(mr.g * m.params.y, 0.05, 1.0);
  float metallic = clamp(mr.b * m.params.x, 0.0, 1.0);
  float ao = 1.0 + m.slots[7].z * (texture(occlusion_map, slot_uv(3)).r - 1.0);
  vec3 emission = pow(texture(emissive_map, slot_uv(4)).rgb, vec3(2.2)) * m.emissive.rgb * m.emissive.w;
  float transmission = clamp(m.extra.x * ext_texel(TRANSMISSION_SLOT).r, 0.0, 1.0);
  vec3 v = normalize(m.eye.xyz - v_position);
  vec3 ng;
  if ((flags & 1) != 0) {
    // No normals in the file: each face its own, turned to the eye (the sign of a screen-space
    // derivative depends on which way the backend's y runs).
    ng = normalize(cross(dFdx(v_position), dFdy(v_position)));
    if (dot(ng, v) < 0.0) ng = -ng;
  } else {
    ng = normalize(v_normal);
    if (!gl_FrontFacing) ng = -ng;
  }
  vec3 n = perturb_normal(ng, v_position, slot_uv(2), m.slots[5].z, m.slots[4].x < 0.5);
  vec3 f0 = mix(vec3(0.04), albedo, metallic);
  float diffuse = 1.0 - transmission;
  if ((flags & SPEC_GLOSS) != 0) {
    // KHR_materials_pbrSpecularGlossiness, as the extension converts it: F0 the specular
    // colour, the roughness one less the glossiness, and the diffuse what the specular leaves.
    // Its texture is bound as the metallic-roughness one, and the roughness float is the
    // glossiness.
    vec4 sg = texture(metal_rough_map, slot_uv(1));
    f0 = m.specular.rgb * pow(sg.rgb, vec3(2.2));
    metallic = 0.0;
    rough = clamp(1.0 - m.params.y * sg.a, 0.05, 1.0);
    albedo *= 1.0 - max3(f0);
  }
  bool extended = (flags & EXTENDED) != 0;
  if ((flags & SPECULAR) != 0) {
    // KHR_materials_specular (and _ior): a dielectric's reflectance by its index of refraction,
    // tinted by the specular colour and weighed by the specular strength, F90 too.
    vec3 tint = m.specular.rgb * pow(ext_texel(SPECULAR_COLOR_SLOT).rgb, vec3(2.2));
    float weight = m.specular.w * ext_texel(SPECULAR_SLOT).a;
    vec3 f0d = min(vec3(m.dielectric.x) * tint, vec3(1.0)) * weight;
    f0 = mix(f0d, albedo, metallic);
    x_f90 = mix(vec3(weight), vec3(1.0), metallic);
  }
  if ((flags & SHEEN) != 0) {
    x_sheen = m.sheen.rgb * pow(ext_texel(SHEEN_COLOR_SLOT).rgb, vec3(2.2));
    x_sheen_rough = clamp(m.sheen.w * ext_texel(SHEEN_ROUGHNESS_SLOT).a, 0.0, 1.0);
  }
  if ((flags & ANISOTROPY) != 0) {
    // The direction in the tangent frame (red and green, from -1 to 1), turned by the rotation;
    // the strength times blue. Without a texture, along the tangent at full strength.
    vec2 dir = vec2(1.0, 0.0);
    float strength = m.dielectric.y;
    if (ext_unit(ANISOTROPY_SLOT) >= 0) {
      vec3 a = ext_texel(ANISOTROPY_SLOT).rgb;
      dir = a.rg * 2.0 - 1.0;
      strength *= a.b;
    }
    float r = m.dielectric.z;
    dir = vec2(cos(r) * dir.x - sin(r) * dir.y, sin(r) * dir.x + cos(r) * dir.y);
    mat3 frame;
    bool framed = (m.slots[4].x < 0.5 && vertex_frame(n, frame)) || cotangent_frame(n, v_position, slot_uv(2), frame);
    if (framed && length(dir) > 1e-4) {
      x_t = normalize(frame[0] * dir.x + frame[1] * dir.y);
      x_t = normalize(x_t - n * dot(n, x_t));
      x_b = normalize(cross(n, x_t));
      x_aniso = clamp(strength, 0.0, 1.0);
    }
  }
  if ((flags & IRIDESCENCE) != 0) {
    x_film = m.film.x * ext_texel(IRIDESCENCE_SLOT).r;
    float thickness = m.film.w;
    if (ext_unit(IRIDESCENCE_THICKNESS_SLOT) >= 0) {
      thickness = mix(m.film.z, m.film.w, ext_texel(IRIDESCENCE_THICKNESS_SLOT).g);
    }
    x_film_f = iridescent(m.film.y, max(dot(n, v), 1e-4), thickness, f0);
  }
  if ((flags & DIFFUSE_TRANSMISSION) != 0) {
    x_dt = clamp(m.diffuse_transmission.w * ext_texel(DIFFUSE_TRANSMISSION_SLOT).a, 0.0, 1.0);
    x_dt_color = m.diffuse_transmission.rgb * pow(ext_texel(DIFFUSE_TRANSMISSION_COLOR_SLOT).rgb, vec3(2.2));
    if ((flags & SCATTER) != 0) {
      // KHR_materials_volume_scatter: a dense scattering volume under a diffusely transmitting
      // surface is seen as a diffuse surface of its multi-scatter albedo (as the extension
      // defines that colour): light let in comes back out so tinted, and what goes on through
      // to the far side is tinted too and attenuated over the volume's thickness.
      vec3 ms = m.scatter.rgb;
      x_dt_back = x_dt_color * ms;
      float thickness = m.volume.x * ext_texel(THICKNESS_SLOT).g;
      vec3 through = m.volume.z > 0.0 ? pow(m.attenuation.rgb, vec3(thickness / m.volume.z)) : vec3(1.0);
      x_dt_color *= ms * through;
    }
  }
  // Lit by the viewer's key, fill and sky; by the file's lights alone; or by the environment
  // and the file's lights.
  x_env = lights.info.z > 0.5;
  bool own = lights.info.y > 0.5;
  bool viewer = !own && !x_env;
  int count = (own || x_env) ? min(int(lights.info.x + 0.5), MAX_LIGHTS) : 0;
  float cc = m.extra.y;
  float cc_rough = clamp(m.extra.z, 0.03, 1.0);
  vec3 ncc = ng;
  if (cc > 0.0) {
    cc *= ext_texel(CLEARCOAT_SLOT).r;
    cc_rough = clamp(m.extra.z * ext_texel(CLEARCOAT_ROUGHNESS_SLOT).g, 0.03, 1.0);
    if (ext_unit(CLEARCOAT_NORMAL_SLOT) >= 0) {
      // The coat's own normal map, in the frame of its own texture coordinates.
      vec2 uv = ext_uv(CLEARCOAT_NORMAL_SLOT);
      vec3 t_n = ext_texel(CLEARCOAT_NORMAL_SLOT).xyz * 2.0 - 1.0;
      t_n.xy *= m.ext_slots[CLEARCOAT_NORMAL_SLOT * 2 + 1].z;
      mat3 frame;
      bool framed = (m.ext_slots[CLEARCOAT_NORMAL_SLOT * 2].x < 0.5 && vertex_frame(ng, frame))
        || cotangent_frame(ng, v_position, uv, frame);
      if (framed) ncc = normalize(frame * t_n);
    }
  }
  vec3 color = vec3(0.0);
  vec3 layer = vec3(0.0);
  for (int i = 0; i < count; i++) {
    vec3 l;
    vec3 radiance = file_light(i, v_position, l);
    color += extended ? shade_ext(n, v, l, radiance, albedo, metallic, rough, f0, diffuse)
                      : shade(n, v, l, radiance, albedo, metallic, rough, f0, diffuse);
    if (cc > 0.0) layer += coat(ncc, v, l, radiance, cc_rough);
  }
  if (viewer) {
    color = extended
      ? shade_ext(n, v, normalize(KEY_DIR), KEY_COLOR, albedo, metallic, rough, f0, diffuse)
        + shade_ext(n, v, normalize(FILL_DIR), FILL_COLOR, albedo, metallic, rough, f0, diffuse)
      : shade(n, v, normalize(KEY_DIR), KEY_COLOR, albedo, metallic, rough, f0, diffuse)
        + shade(n, v, normalize(FILL_DIR), FILL_COLOR, albedo, metallic, rough, f0, diffuse);
  }
  if (!own) {
    if (extended) {
      color += ambient_ext(n, v, albedo, metallic, rough, f0, diffuse) * ao;
    } else {
      vec3 fa = env_brdf(f0, rough, max(dot(n, v), 1e-4));
      color += (ambient_light(n) * albedo * (1.0 - metallic) * (1.0 - fa) * diffuse
                + glossy_light(reflect(-v, n), rough) * fa) * ao;
    }
  }
  if (cc > 0.0) {
    float fc = 0.04 + 0.96 * pow(1.0 - max(dot(ncc, v), 0.0), 5.0);
    if (viewer) {
      layer = coat(ncc, v, normalize(KEY_DIR), KEY_COLOR, cc_rough)
            + coat(ncc, v, normalize(FILL_DIR), FILL_COLOR, cc_rough) + sky(reflect(-v, ncc)) * fc * ao;
    } else if (x_env) {
      layer += env_glossy(reflect(-v, ncc), cc_rough) * fc * ao;
    }
    color = color * (1.0 - cc * fc) + cc * layer;
  }
  color += emission;
  // Tone mapping on luminance, so hue is kept.
  float lum = dot(color, vec3(0.2126, 0.7152, 0.0722));
  color *= (1.0 + lum / 2.25) / (1.0 + lum);
  float alpha = mode < 0.5 ? 1.0 : base.a;
  float edge = 0.04 + 0.96 * pow(1.0 - max(dot(n, v), 0.0), 5.0);
  if ((flags & 4) != 0) {
    // What is not reflected passes through: the copy of the frame, refracted.
    vec3 fa = env_brdf(f0, rough, max(dot(n, v), 1e-4));
    float thickness = m.volume.x * ext_texel(THICKNESS_SLOT).g;
    color += transmission * (1.0 - fa) * refracted(n, v, albedo, rough, thickness);
  } else {
    // Nothing to refract (a transmissive surface drawn blended): approximated by its edge.
    alpha = mix(alpha, 0.2 + 0.8 * edge, transmission);
  }
  out_color = vec4(pow(clamp(color, 0.0, 1.0), vec3(1.0 / 2.2)), alpha);
  float peak = max(emission.r, max(emission.g, emission.b));
  if (peak > 1.0) out_glow = vec4(emission * ((peak - 1.0) / peak), alpha);
}
