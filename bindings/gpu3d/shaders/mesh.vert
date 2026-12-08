#version 450
// A mesh's vertex: into world space for the lighting, by the draw's model matrix — and first by
// its skin's joints, four weighted, where the draw is skinned. Its tangent goes as its position
// does, the bitangent's sign flipped by a mirroring matrix (the normal's cross product with it
// flips there, where the bitangent itself would not). SDL_GPU's bindings for SPIR-V: a
// vertex shader's storage buffers in set 0, its uniforms in set 1. An instanced draw is drawn
// once an instance, each placed by its own matrix after the draw's and its colour tinted.
layout(location = 0) in vec3 a_position;
layout(location = 1) in vec3 a_normal;
layout(location = 2) in vec2 a_uv0;
layout(location = 3) in vec2 a_uv1;
layout(location = 4) in vec4 a_color;
layout(location = 5) in vec4 a_joints;
layout(location = 6) in vec4 a_weights;
layout(location = 7) in vec4 a_tangent;

layout(std430, set = 0, binding = 0) readonly buffer Joints { mat4 joints[]; };
// Five vec4s an instance: its model matrix's columns, then its tint.
layout(std430, set = 0, binding = 1) readonly buffer Instances { vec4 instances[]; };
layout(std140, set = 1, binding = 0) uniform Camera { mat4 view; mat4 projection; } cam;
// `skin.x` is the draw's first joint in the buffer, `skin.y` 1 where it is skinned, `skin.z` how
// many pixels across a point is drawn (read only where the draw is of points), `skin.w` the
// draw's first instance in the buffer, or -1 where it is not instanced.
layout(std140, set = 1, binding = 1) uniform Draw { mat4 model; mat4 normal_matrix; vec4 skin; } d;

layout(location = 0) out vec3 v_position;
layout(location = 1) out vec3 v_normal;
layout(location = 2) out vec2 v_uv0;
layout(location = 3) out vec2 v_uv1;
layout(location = 4) out vec4 v_color;
layout(location = 5) out vec4 v_tangent;

void main() {
  vec4 p = vec4(a_position, 1.0);
  vec3 n = a_normal;
  vec3 t = a_tangent.xyz;
  if (d.skin.y > 0.5) {
    int first = int(d.skin.x);
    mat4 s = a_weights.x * joints[first + int(a_joints.x)] + a_weights.y * joints[first + int(a_joints.y)]
           + a_weights.z * joints[first + int(a_joints.z)] + a_weights.w * joints[first + int(a_joints.w)];
    p = s * p;
    n = mat3(s) * n;
    t = mat3(s) * t;
  }
  mat4 model = d.model;
  mat3 normal_matrix = mat3(d.normal_matrix);
  vec4 tint = vec4(1.0);
  if (d.skin.w >= 0.0) {
    int at = (int(d.skin.w) + gl_InstanceIndex) * 5;
    mat4 placed = mat4(instances[at], instances[at + 1], instances[at + 2], instances[at + 3]);
    model = placed * model;
    normal_matrix = transpose(inverse(mat3(placed))) * normal_matrix;
    tint = instances[at + 4];
  }
  vec4 world = model * p;
  v_position = world.xyz;
  v_normal = normal_matrix * n;
  v_uv0 = a_uv0;
  v_uv1 = a_uv1;
  v_color = a_color * tint;
  v_tangent = vec4(mat3(model) * t, a_tangent.w * sign(determinant(mat3(model))));
  gl_Position = cam.projection * cam.view * world;
  gl_PointSize = d.skin.z;
}
