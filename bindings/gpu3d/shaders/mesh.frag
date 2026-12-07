#version 450
// Metallic-roughness shading under a key and a fill light, with a sky-to-ground ambient the
// occlusion map darkens, a clearcoat layer and refraction through a volume — the lighting of
// lyra/examples/raylib/gltf_viewer.lyra, whose frames this is compared against — or, asked, under
// the file's own KHR_lights_punctual lights alone (`Lights`). SDL_GPU's
// bindings for SPIR-V: a fragment shader's samplers in set 2, its uniforms in set 3.
layout(set = 2, binding = 0) uniform sampler2D base_map;
layout(set = 2, binding = 1) uniform sampler2D metal_rough_map;
layout(set = 2, binding = 2) uniform sampler2D normal_map;
layout(set = 2, binding = 3) uniform sampler2D occlusion_map;
layout(set = 2, binding = 4) uniform sampler2D emissive_map;
// The frame as the opaque draws left it, mipmapped: what a transmissive draw refracts.
layout(set = 2, binding = 5) uniform sampler2D behind_map;

// Each texture slot is two vec4s: (uv set, offset x, offset y, rotation), (scale x, scale y,
// strength, unused) — base, metallic-roughness, normal, occlusion, emissive in that order.
// `params` is (metallic, roughness, alpha mode 0/1/2 opaque/mask/blend, alpha cutoff);
// `extra` (transmission, clearcoat, clearcoat roughness, flags: 1 flat, 2 unlit, 4 refracting
// `behind_map`); `volume` (thickness in the world's units, index of refraction, attenuation
// distance, 0 for none), `attenuation` its colour.
layout(std140, set = 3, binding = 0) uniform Material {
  vec4 base_color;
  vec4 slots[10];
  vec4 params;
  vec4 emissive;
  vec4 extra;
  vec4 volume;
  vec4 attenuation;
  vec4 eye;
} m;

// The file's lights, placed in the world the frame is drawn in: `info.x` how many (at most
// MAX_LIGHTS), `info.y` 1 to light by them alone (no key, fill or sky), 0 to ignore them. Each
// light: position (xyz) and range (w, 0 for none); the direction it shines (xyz) and its kind
// (w: 0 directional, 1 point, 2 spot); its colour times its intensity; the cosines of its outer
// and inner cones (a spot's).
#define MAX_LIGHTS 8
layout(std140, set = 3, binding = 1) uniform Lights {
  vec4 info;
  vec4 position[MAX_LIGHTS];
  vec4 direction[MAX_LIGHTS];
  vec4 color[MAX_LIGHTS];
  vec4 cone[MAX_LIGHTS];
} lights;

// The projection times the view, and (width, height, behind_map's levels, 0).
layout(std140, set = 3, binding = 2) uniform Frame {
  mat4 view_projection;
  vec4 size;
} frame;

layout(location = 0) in vec3 v_position;
layout(location = 1) in vec3 v_normal;
layout(location = 2) in vec2 v_uv0;
layout(location = 3) in vec2 v_uv1;
layout(location = 4) in vec4 v_color;
layout(location = 0) out vec4 out_color;

const float PI = 3.14159265;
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

// The normal map's normal in the tangent frame rebuilt per pixel from the derivatives of the
// position and the map's UVs (Schüler's cotangent frame), so no tangents are needed.
vec3 perturb_normal(vec3 n, vec3 p, vec2 uv, float strength) {
  vec3 t_n = texture(normal_map, uv).xyz * 2.0 - 1.0;
  t_n.xy *= strength;
  vec3 dp1 = dFdx(p);
  vec3 dp2 = dFdy(p);
  vec2 duv1 = dFdx(uv);
  vec2 duv2 = dFdy(uv);
  vec3 dp2perp = cross(dp2, n);
  vec3 dp1perp = cross(n, dp1);
  vec3 t = dp2perp * duv1.x + dp1perp * duv2.x;
  vec3 b = dp2perp * duv1.y + dp1perp * duv2.y;
  float len2 = max(dot(t, t), dot(b, b));
  if (len2 < 1e-20) return n;
  float s = inversesqrt(len2);
  return normalize(mat3(t * s, b * s, n) * t_n);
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

// What reaches the eye through a transmissive surface at the pixel: the view ray refracted
// into the volume and carried through its thickness, where it leaves projected onto the frame
// the opaque draws made, sampled blurrier the rougher the surface (the glTF sample viewer's
// screen-space transmission), tinted by the base colour and the volume's attenuation.
vec3 refracted(vec3 n, vec3 v, vec3 albedo, float rough) {
  float ior = max(m.volume.y, 1.0);
  vec3 ray = normalize(refract(-v, n, 1.0 / ior)) * m.volume.x;
  vec4 clip = frame.view_projection * vec4(v_position + ray, 1.0);
  vec2 uv = clip.xy / clip.w * 0.5 + 0.5;
  uv.y = 1.0 - uv.y;
  float lod = log2(frame.size.x) * rough * clamp(ior * 2.0 - 2.0, 0.0, 1.0);
  // The frame holds tone-mapped, encoded colour: decoded, it is added after tone mapping.
  vec3 behind = pow(textureLod(behind_map, uv, lod).rgb, vec3(2.2));
  vec3 through = vec3(1.0);
  if (m.volume.z > 0.0) through = pow(m.attenuation.rgb, vec3(length(ray) / m.volume.z));
  return behind * albedo * through;
}

void main() {
  vec4 texel = texture(base_map, slot_uv(0));
  // Only the texture is decoded from sRGB: the factor and vertex colours are already linear.
  vec4 base = vec4(pow(texel.rgb, vec3(2.2)), texel.a) * m.base_color * v_color;
  float mode = m.params.z;
  if (mode > 0.5 && mode < 1.5 && base.a < m.params.w) discard;
  int flags = int(m.extra.w + 0.5);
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
  float transmission = clamp(m.extra.x, 0.0, 1.0);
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
  vec3 n = perturb_normal(ng, v_position, slot_uv(2), m.slots[5].z);
  vec3 f0 = mix(vec3(0.04), albedo, metallic);
  float diffuse = 1.0 - transmission;
  bool own = lights.info.y > 0.5;
  int count = own ? min(int(lights.info.x + 0.5), MAX_LIGHTS) : 0;
  float cc = m.extra.y;
  float cc_rough = clamp(m.extra.z, 0.03, 1.0);
  vec3 color = vec3(0.0);
  vec3 layer = vec3(0.0);
  if (own) {
    for (int i = 0; i < count; i++) {
      vec3 l;
      vec3 radiance = file_light(i, v_position, l);
      color += shade(n, v, l, radiance, albedo, metallic, rough, f0, diffuse);
      if (cc > 0.0) layer += coat(ng, v, l, radiance, cc_rough);
    }
  } else {
    color = shade(n, v, normalize(KEY_DIR), KEY_COLOR, albedo, metallic, rough, f0, diffuse)
          + shade(n, v, normalize(FILL_DIR), FILL_COLOR, albedo, metallic, rough, f0, diffuse);
    vec3 fa = env_brdf(f0, rough, max(dot(n, v), 1e-4));
    color += (sky(n) * albedo * (1.0 - metallic) * (1.0 - fa) * diffuse + sky_blurred(reflect(-v, n), rough) * fa) * ao;
  }
  if (cc > 0.0) {
    float fc = 0.04 + 0.96 * pow(1.0 - max(dot(ng, v), 0.0), 5.0);
    if (!own) {
      layer = coat(ng, v, normalize(KEY_DIR), KEY_COLOR, cc_rough)
            + coat(ng, v, normalize(FILL_DIR), FILL_COLOR, cc_rough) + sky(reflect(-v, ng)) * fc * ao;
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
    color += transmission * (1.0 - fa) * refracted(n, v, albedo, rough);
  } else {
    // Nothing to refract (a transmissive surface drawn blended): approximated by its edge.
    alpha = mix(alpha, 0.2 + 0.8 * edge, transmission);
  }
  out_color = vec4(pow(clamp(color, 0.0, 1.0), vec3(1.0 / 2.2)), alpha);
}
