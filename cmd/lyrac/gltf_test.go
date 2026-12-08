package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"maps"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// std.gltf reads one model written three ways — a GLB, a .gltf with its buffer a data URI,
// and a .gltf beside its .bin and a texture named with an escaped space — and each must give
// the same model: an interleaved, strided vertex view of float positions, normalized u16
// texture coordinates, u8 joints and normalized u8 weights; normals with a sparse accessor
// over them; indices of each of the three widths; a material with KHR_texture_transform,
// KHR_materials_emissive_strength and the shading extensions (transmission, volume, clearcoat,
// sheen, specular, anisotropy, iridescence, diffuse transmission); a node hierarchy of TRS and a matrix; a skin; and a clip
// with a Linear translation, a Linear rotation (slerped), a Step scale and a CubicSpline
// translation; a morph target given by a sparse accessor with no view, blended by the mesh's
// default weight at rest and by a weights channel posed. Every value printed is worked out
// here by hand. A required extension it does not read, a GLB cut short, and a buffer that is
// not there are refused, each saying why.
func TestRun_GltfReadsEveryAccessorNodeSkinAndClip(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	dir := t.TempDir()

	bin, doc := gltfFixture()
	png := []byte{137, 80, 78, 71, 13, 10, 26, 10, 1, 2, 3, 4}
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}

	whole := fixtureGLB(png)
	glb := write("model.glb", whole)

	embedded := write("embedded.gltf", gltfWith(doc, func(d map[string]any) {
		d["buffers"] = []any{map[string]any{"byteLength": len(bin), "uri": "data:application/octet-stream;base64," + base64.StdEncoding.EncodeToString(bin)}}
		d["images"] = []any{map[string]any{"uri": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}}
	}))

	write("model.bin", bin)
	write("tex one.png", png)
	separate := write("separate.gltf", gltfWith(doc, func(d map[string]any) {
		d["buffers"] = []any{map[string]any{"byteLength": len(bin), "uri": "model.bin"}}
		d["images"] = []any{map[string]any{"uri": "tex%20one.png"}}
	}))

	draco := write("draco.gltf", gltfWith(doc, func(d map[string]any) {
		d["extensionsRequired"] = []any{"KHR_draco_mesh_compression"}
	}))
	cutJSON := write("cut-json.glb", whole[:40])
	cutBin := write("cut-bin.glb", whole[:len(whole)-8])
	missing := write("missing.gltf", gltfWith(doc, func(d map[string]any) {
		d["buffers"] = []any{map[string]any{"byteLength": len(bin), "uri": "nowhere.bin"}}
	}))

	program := `import std.gltf.{ read_gltf, morphed, Model, Pose, Primitive, Linear, Step, CubicSpline, Opaque, Mask, Blend, Target,
  Translation, Rotation, Scale, Weights, TextureOffset, TextureRotation, TextureScale,
  BaseColorFactor, EmissiveFactor, MetallicFactor, RoughnessFactor, EmissiveStrength, Visible, Unread, Directional, Point, Spot }
import std.math.{ Vec3, Quat, Mat4 }

let main = () => {
  for path in [GLB, EMBEDDED, SEPARATE] {
    match read_gltf(path) {
      Ok(m) => report(m),
      Err(why) => println("error: ${why}"),
    }
  }
  for path in [DRACO, CUT_JSON, CUT_BIN, MISSING] {
    match read_gltf(path) {
      Ok(_) => println("read"),
      Err(why) => println("error: ${why}"),
    }
  }
}

let report = (m: Model) -> void => {
  let mesh = m.meshes[0]
  println("${mesh.name}: ${mesh.primitives.len()} primitives")
  let p = mesh.primitives[0]
  println("positions ${floats(p.positions)}")
  println("normals ${floats(p.normals)}")
  println("uv0 ${floats(p.uv0)}")
  println("joints ${ints(p.joints)}")
  println("weights ${floats(p.weights)}")
  println("min ${vec(p.min)} max ${vec(p.max)}")
  println("targets ${p.targets.len()} weights ${floats(mesh.weights)} offsets ${floats(p.targets[0].positions)}")
  for q in mesh.primitives {
    println("mode ${q.mode} material ${q.material} indices ${ints(q.indices)}")
    println("  in variants ${q.material_in(0)} ${q.material_in(1)} ${q.material_in(2)}")
  }
  println("variants ${m.variants.join(" ")}")
  let mat = m.materials[0]
  println("base ${floats(mat.base_color.slice(0, 4))} metallic ${f(mat.metallic)} roughness ${f(mat.roughness)}")
  let alpha = match mat.alpha_mode {
    Opaque => "opaque",
    Mask => "mask",
    Blend => "blend",
  }
  println("alpha ${alpha} ${f(mat.alpha_cutoff)} double ${mat.double_sided} emissive ${vec(mat.emissive)} x ${f(mat.emissive_strength)}")
  println("transmission ${f(mat.transmission)} ior ${f(mat.ior)} thickness ${f(mat.thickness)} attenuation ${vec(mat.attenuation_color)} over ${f(mat.attenuation_distance)} dispersion ${f(mat.dispersion)}")
  println("clearcoat ${f(mat.clearcoat)} normal ${mat.clearcoat_normal_texture.texture} x ${f(mat.clearcoat_normal_texture.strength)} sheen ${vec(mat.sheen_color)} ${f(mat.sheen_roughness)} texture ${mat.sheen_color_texture.texture}")
  println("specular ${f(mat.specular)} ${vec(mat.specular_color)} anisotropy ${f(mat.anisotropy_strength)} ${f(mat.anisotropy_rotation)} texture ${mat.anisotropy_texture.texture} set ${mat.anisotropy_texture.uv_set}")
  println("iridescence ${f(mat.iridescence)} ${f(mat.iridescence_ior)} ${f(mat.iridescence_thickness_min)} to ${f(mat.iridescence_thickness_max)} diffuse transmission ${f(mat.diffuse_transmission)} ${vec(mat.diffuse_transmission_color)} scatters ${mat.scatters} ${vec(mat.multiscatter_color)}")
  let sg = m.materials[1]
  println("spec-gloss ${sg.specular_glossiness} diffuse ${floats(sg.base_color.slice(0, 4))} texture ${sg.base_color_texture.texture} specular ${vec(sg.specular_color)} glossiness ${f(sg.glossiness)} texture ${sg.metallic_roughness_texture.texture} metallic ${f(sg.metallic)}")
  let t = mat.base_color_texture
  println("texture ${t.texture} set ${t.uv_set} offset ${f(t.offset_x)} ${f(t.offset_y)} rotation ${f(t.rotation)} scale ${f(t.scale_x)} ${f(t.scale_y)}")
  let s = m.samplers[m.textures[0].sampler]
  println("sampler ${s.mag_filter} ${s.min_filter} ${s.wrap_s} ${s.wrap_t}")
  println("image ${m.images[0].mime} ${m.images[0].bytes.len()} bytes")
  for n in m.nodes {
    println("node ${n.name} parent ${n.parent} children ${n.children.len()} mesh ${n.mesh} skin ${n.skin}")
    for i in n.placed(Mat4.identity()) {
      if n.instances.len() > 0 { println("  instance at ${vec(i.point(Vec3.zero()))} x ${f(i.direction(Vec3 { x: 1.0, y: 0.0, z: 0.0 }).length())}") }
    }
  }
  var shown: []string = []
  for n in m.shown_nodes() { shown.push("${n}") }
  println("shown ${shown.join(" ")} drawn ${drawn(m, m.rest_pose())}")
  let rest = m.world_matrices(m.rest_pose())
  for i in 0..<rest.len() {
    println("world ${i} at ${vec3_at(rest[i], 12)} x ${f(rest[i].m[0])}")
  }
  let joints = m.joint_matrices(0, rest)
  for i in 0..<joints.len() {
    println("joint ${i} at ${vec3_at(joints[i], 12)} x ${f(joints[i].m[0])}")
  }
  let still = m.rest_pose()
  println("rest weights ${floats(still.weights[0])} vertex 3 ${vertex(morphed(p, still.weights[0]), 3)}")
  match m.bounds(rest) {
    Some((lo, hi)) => println("bounds ${vec(lo)} to ${vec(hi)}"),
    None => println("no bounds"),
  }
  let clip = m.animations[0]
  println("clip ${clip.name} ${clip.channels.len()} channels over ${f(clip.duration)}")
  for c in clip.channels {
    let how = match c.interpolation {
      Linear => "linear",
      Step => "step",
      CubicSpline => "cubic",
    }
    println("channel node ${c.node} material ${c.material} ${how} ${target_name(c.target)} ${c.times.len()} keys ${c.values.len()} values")
  }
  for time in [0.5, 1.5, 9.0] {
    let pose = m.posed(0, f32(time))
    println("at ${f(f32(time))}: ${vec(pose.translations[1])} ${quat(pose.rotations[3])} ${vec(pose.scales[1])} ${vec(pose.translations[3])}")
    let mat = pose.material_at(0)
    let t = mat.base_color_texture
    println("  offset ${f(t.offset_x)} ${f(t.offset_y)} base ${floats(mat.base_color.slice(0, 4))} rotation ${f(mat.emissive_texture.rotation)} scale ${vec(pose.scales[3])}")
    println("  weights ${floats(pose.weights[0])} vertex 3 ${vertex(morphed(p, pose.weights[0]), 3)}")
    println("  drawn ${drawn(m, pose)}")
    for l in m.placed_lights(pose, m.world_matrices(pose)) { println("  lit by ${l.light.name}") }
  }
  for l in m.lights {
    let kind = match l.kind {
      Directional => "directional",
      Point => "point",
      Spot => "spot",
    }
    println("light ${l.name} ${kind} ${vec(l.color)} x ${f(l.intensity)} range ${f(l.range)} cone ${f(l.inner_cone)} to ${f(l.outer_cone)}")
  }
  for p in m.placed_lights(m.rest_pose(), rest) {
    println("placed ${p.light.name} at ${vec(p.position)} toward ${vec(p.direction)}")
  }
  for e in m.environments {
    println("environment ${e.name} shown ${m.shown_environment()} turn ${quat(e.rotation)} x ${f(e.intensity)} size ${e.specular_size} levels ${e.specular_images.len()} faces ${e.specular_images[0].len()} harmonics ${e.irradiance.len()} ${f(e.irradiance[1])} ${f(e.irradiance[26])}")
  }
  for c in m.cameras {
    let kind = if c.orthographic { "orthographic" } else { "perspective" }
    println("camera ${c.name} ${kind} yfov ${f(c.yfov)} aspect ${f(c.aspect)} mag ${f(c.xmag)} ${f(c.ymag)} depth ${f(c.znear)} to ${f(c.zfar)}")
  }
  for p in m.placed_cameras(rest) {
    println("placed camera ${p.camera.name} on node ${p.node} at ${vec(p.world.point(Vec3.zero()))}")
  }
}

let target_name = pure (t: Target) -> string => match t {
  Translation => "translation",
  Rotation => "rotation",
  Scale => "scale",
  Weights => "weights",
  Visible => "visible",
  TextureOffset(s) => "offset ${s}",
  TextureRotation(s) => "rotation ${s}",
  TextureScale(s) => "scale ${s}",
  BaseColorFactor => "base",
  EmissiveFactor => "emissive",
  MetallicFactor => "metallic",
  RoughnessFactor => "roughness",
  EmissiveStrength => "strength",
  Unread => "unread",
}

let drawn = pure (m: Model, pose: Pose) -> string => {
  var out: []string = []
  for n in m.drawn_nodes(pose) { out.push("${n}") }
  out.join(" ")
}

let f = pure (x: f32) -> string => f64(x).to_fixed(3)

let floats = pure (xs: []f32) -> string => {
  var out: []string = []
  for x in xs { out.push(f(x)) }
  out.join(" ")
}

let ints = pure (xs: []u32) -> string => {
  var out: []string = []
  for x in xs { out.push("${x}") }
  out.join(" ")
}

let vec = pure (v: Vec3) -> string => "(${f(v.x)} ${f(v.y)} ${f(v.z)})"

let vertex = pure (p: Primitive, v: i64) -> string =>
  "(${f(p.positions[v * 3])} ${f(p.positions[v * 3 + 1])} ${f(p.positions[v * 3 + 2])})"

let quat = pure (q: Quat) -> string => "(${f(q.x)} ${f(q.y)} ${f(q.z)} ${f(q.w)})"

let vec3_at = pure (m: Mat4, at: i64) -> string => "(${f(m.m[at])} ${f(m.m[at + 1])} ${f(m.m[at + 2])})"
`
	for name, path := range map[string]string{"GLB": glb, "EMBEDDED": embedded, "SEPARATE": separate, "DRACO": draco, "CUT_JSON": cutJSON, "CUT_BIN": cutBin, "MISSING": missing} {
		program = strings.ReplaceAll(program, name, `"`+path+`"`)
	}
	src := write("main.lyra", []byte(program))
	stdout, stderr, code := captureRun(t, "run", src)
	if code != 0 {
		t.Fatalf("exit %d\nstderr: %s", code, stderr)
	}

	c225, s225 := math.Cos(math.Pi/8), math.Sin(math.Pi/8)
	// The cubic segment from key 0 to key 1 at u = 0.5 (dt 1): h00 v0 + h10 out0 + h01 v1 + h11 in1.
	cubic := func(v0, out0, v1, in1 float64) float64 { return 0.5*v0 + 0.125*out0 + 0.5*v1 - 0.125*in1 }
	model := []string{
		"body: 3 primitives",
		"positions 0.000 0.000 0.000 1.000 0.000 0.000 0.000 1.000 0.000 1.000 1.000 0.000",
		"normals 0.000 0.000 1.000 0.000 0.000 1.000 0.000 0.000 -1.000 0.000 0.000 1.000",
		"uv0 0.000 0.000 1.000 0.000 0.000 1.000 " + fx(32768.0/65535) + " 1.000",
		"joints 0 0 0 0 0 0 0 0 0 0 0 0 1 0 0 0",
		"weights 1.000 0.000 0.000 0.000 1.000 0.000 0.000 0.000 1.000 0.000 0.000 0.000 1.000 0.000 0.000 0.000",
		"min (0.000 0.000 0.000) max (1.000 1.000 0.000)",
		"targets 1 weights 0.250 offsets 0.000 0.000 0.000 0.000 0.000 0.000 0.000 0.000 0.000 0.000 0.000 2.000",
		"mode 4 material 0 indices 0 1 2 2 1 3",
		"  in variants 0 0 0",
		// KHR_materials_variants: dawn (1) maps it to material 0; dusk, which nothing maps,
		// and a variant past the file's keep its own.
		"mode 4 material -1 indices 0 2 3",
		"  in variants -1 0 -1",
		"mode 4 material -1 indices 3 2 1",
		"  in variants -1 -1 -1",
		"variants dusk dawn",
		"base 0.500 0.250 1.000 0.750 metallic 0.200 roughness 0.600",
		"alpha mask 0.300 double true emissive (1.000 0.500 0.000) x 4.000",
		"transmission 0.500 ior 1.400 thickness 0.300 attenuation (0.500 0.600 0.700) over 2.000 dispersion 4.000",
		"clearcoat 0.300 normal 0 x 2.000 sheen (0.100 0.200 0.300) 0.400 texture 0",
		"specular 0.500 (0.900 0.800 0.700) anisotropy 0.600 0.700 texture 0 set 1",
		// The film's least thickness its default, 100 nm.
		"iridescence 0.800 1.600 100.000 to 500.000 diffuse transmission 0.250 (0.500 1.000 0.500) scatters true (0.200 0.500 0.600)",
		"spec-gloss true diffuse 0.500 0.500 0.250 1.000 texture 0 specular (0.100 0.200 0.300) glossiness 0.700 texture 0 metallic 0.000",
		"texture 0 set 0 offset 0.100 0.200 rotation 0.500 scale 2.000 3.000",
		"sampler 9728 9987 33071 33648",
		"image image/png 12 bytes",
		"node root parent -1 children 2 mesh 0 skin 0",
		"node j0 parent 0 children 1 mesh -1 skin -1",
		"node j1 parent 1 children 0 mesh -1 skin -1",
		"node spline parent 0 children 0 mesh -1 skin -1",
		"  instance at (1.000 0.000 0.000) x 1.000",
		"  instance at (3.000 0.000 0.000) x 2.000",
		"  instance at (3.000 2.000 0.000) x 3.000",
		// The spline node is hidden by KHR_node_visibility; j0 is shown until the clip hides it.
		"shown 0 1 2 3 drawn 0 1 2",
		"world 0 at (0.000 1.000 0.000) x 1.000",
		"world 1 at (1.000 1.000 0.000) x 1.000",
		"world 2 at (1.000 1.000 3.000) x 2.000",
		"world 3 at (0.000 1.000 0.000) x 1.000",
		"joint 0 at (1.000 1.000 0.000) x 1.000",
		"joint 1 at (-1.000 1.000 3.000) x 2.000",
		// Joint 0 moves a vertex by (1, 1, 0); joint 1 doubles it and moves it by (-1, 1, 3):
		// (1,1,0) (2,1,0) (1,2,0) and (1,3,3).
		// The mesh's default weight, a quarter of the offset.
		"rest weights 0.250 vertex 3 (1.000 1.000 0.500)",
		"bounds (1.000 1.000 0.000) to (2.000 3.000 3.000)",
		"clip walk 12 channels over 2.000",
		"channel node 1 material -1 linear translation 3 keys 9 values",
		"channel node 3 material -1 linear rotation 3 keys 12 values",
		"channel node 1 material -1 step scale 3 keys 9 values",
		"channel node 3 material -1 cubic translation 3 keys 27 values",
		// KHR_animation_pointer: a texture slot's transform, a factor, an extension's texture
		// (the sheen colour's, slot 10); a node's property through a pointer.
		"channel node -1 material 0 linear offset 0 3 keys 6 values",
		"channel node -1 material 0 linear base 3 keys 12 values",
		"channel node -1 material 0 linear rotation 4 3 keys 3 values",
		"channel node -1 material 0 linear offset 10 3 keys 6 values",
		"channel node 3 material -1 step scale 3 keys 9 values",
		// A pointer to a property no channel animates (dispersion), kept unread.
		"channel node -1 material -1 linear unread 3 keys 6 values",
		"channel node 0 material -1 linear weights 3 keys 3 values",
		// KHR_node_visibility through a pointer, its keys unsigned bytes.
		"channel node 1 material -1 step visible 3 keys 3 values",
		// t 0.5: translation halfway from (1,0,0) to (3,0,0); rotation halfway to 90° about z
		// (45°); scale still key 0's; the spline's x by Hermite.
		"at 0.500: (2.000 0.000 0.000) (0.000 0.000 " + fx(s225) + " " + fx(c225) + ") (1.000 1.000 1.000) (" + fx(cubic(0, 4, 2, -2)) + " 0.000 0.000)",
		// The colour is a straight blend, not slerped as a rotation's four floats are.
		"  offset 0.250 0.125 base 0.500 0.500 0.000 1.000 rotation 0.500 scale (1.000 1.000 1.000)",
		"  weights 0.500 vertex 3 (1.000 1.000 1.000)",
		"  drawn 0 1 2",
		"  lit by ",
		"  lit by torch",
		// t 1.5: translation halfway from (3,0,0) to (3,2,0); rotation halfway from 90° to
		// 180° (135°); scale key 1's; the spline from key 1 to key 2.
		"at 1.500: (3.000 1.000 0.000) (0.000 0.000 " + fx(math.Sin(3*math.Pi/8)) + " " + fx(math.Cos(3*math.Pi/8)) + ") (2.000 2.000 2.000) (" + fx(cubic(2, 0, 2, 6)) + " 0.000 0.000)",
		"  offset 0.750 0.625 base 0.000 0.500 0.500 0.750 rotation 1.500 scale (2.000 2.000 2.000)",
		"  weights 1.500 vertex 3 (1.000 1.000 3.000)",
		// j0 hidden, and j1 below it with it — its torch out too, as the spec has it.
		"  drawn 0",
		"  lit by ",
		// Past the end, every channel holds its last key.
		"at 9.000: (3.000 2.000 0.000) (0.000 0.000 1.000 0.000) (3.000 3.000 3.000) (2.000 0.000 0.000)",
		"  offset 1.000 1.000 base 0.000 0.000 1.000 0.500 rotation 2.000 scale (3.000 3.000 3.000)",
		"  weights 2.000 vertex 3 (1.000 1.000 4.000)",
		"  drawn 0 1 2",
		"  lit by ",
		"  lit by torch",
		// A spot as written, and a directional light with the extension's defaults.
		"light torch spot (1.000 0.500 0.250) x 20.000 range 9.000 cone 0.200 to 0.500",
		"light  directional (1.000 1.000 1.000) x 1.000 range 0.000 cone 0.000 to " + fx(math.Pi/4),
		// Placed by their nodes, in the order shown: the root's at (0,1,0), and j1's at (1,1,3)
		// under its matrix's scale of 2, each down its -Z, unit length.
		"placed  at (0.000 1.000 0.000) toward (0.000 0.000 -1.000)",
		"placed torch at (1.000 1.000 3.000) toward (0.000 0.000 -1.000)",
		// EXT_lights_image_based's light, which the scene names; its harmonics flattened.
		"environment sky shown 0 turn (0.000 0.600 0.000 0.800) x 2.000 size 1 levels 1 faces 6 harmonics 27 0.500 8.250",
		// A perspective camera and an orthographic one as written, and a perspective one with
		// glTF's defaults left to the viewport: no aspect ratio, no far plane.
		"camera eye perspective yfov 0.500 aspect 1.500 mag 1.000 1.000 depth 0.100 to 50.000",
		"camera  orthographic yfov 0.800 aspect 0.000 mag 2.000 3.000 depth 0.500 to 20.000",
		"camera  perspective yfov 1.000 aspect 0.000 mag 1.000 1.000 depth 0.200 to 0.000",
		// Placed by their nodes in the order shown — j0 at (1,1,0), the spline node at the
		// root's (0,1,0) — and the third, on no node, not at all.
		"placed camera  on node 1 at (1.000 1.000 0.000)",
		"placed camera eye on node 3 at (0.000 1.000 0.000)",
	}
	var want []string
	for range 3 {
		want = append(want, model...)
	}
	want = append(want,
		"error: needs KHR_draco_mesh_compression, which is not read here",
		"error: a GLB whose JSON chunk runs past its end",
		"error: a GLB whose binary chunk runs past its end",
		"error: cannot read the buffer nowhere.bin",
	)
	got := strings.Split(strings.TrimSpace(strings.ReplaceAll(stdout, "-0.000", "0.000")), "\n")
	for i := 0; i < len(want) || i < len(got); i++ {
		var g, w string
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = strings.ReplaceAll(want[i], "-0.000", "0.000")
		}
		if g != w {
			t.Errorf("line %d:\n got %q\nwant %q", i+1, g, w)
		}
	}
}

func fx(x float64) string {
	return strings.Replace(strconv.FormatFloat(x, 'f', 3, 64), "-0.000", "0.000", 1)
}

// gltfFixture is the geometry, skin and clip's buffer, and the document over it with no
// buffers or images: each test file adds its own.
func gltfFixture() ([]byte, map[string]any) {
	var b bytes.Buffer
	le := func(v any) { binary.Write(&b, binary.LittleEndian, v) }
	pad := func() {
		for b.Len()%4 != 0 {
			b.WriteByte(0)
		}
	}
	var views []any
	view := func(start int, stride int, target int) {
		v := map[string]any{"buffer": 0, "byteOffset": start, "byteLength": b.Len() - start}
		if stride > 0 {
			v["byteStride"] = stride
		}
		if target > 0 {
			v["target"] = target
		}
		views = append(views, v)
	}

	// View 0: interleaved vertices, 24 bytes each — position, uv (u16), joints (u8), weights (u8).
	start := b.Len()
	positions := [][3]float32{{0, 0, 0}, {1, 0, 0}, {0, 1, 0}, {1, 1, 0}}
	uvs := [][2]uint16{{0, 0}, {65535, 0}, {0, 65535}, {32768, 65535}}
	for i, p := range positions {
		le(p)
		le(uvs[i])
		if i == 3 {
			le([4]uint8{1, 0, 0, 0})
		} else {
			le([4]uint8{0, 0, 0, 0})
		}
		le([4]uint8{255, 0, 0, 0})
	}
	view(start, 24, 34962)
	// View 1: normals, all +z; view 2: the sparse index (u8) and view 3 its value.
	start = b.Len()
	for range 4 {
		le([3]float32{0, 0, 1})
	}
	view(start, 0, 34962)
	start = b.Len()
	le(uint8(2))
	pad()
	view(start, 0, 0)
	start = b.Len()
	le([3]float32{0, 0, -1})
	view(start, 0, 0)
	// Views 4–6: indices as u16, u32 and u8.
	start = b.Len()
	le([]uint16{0, 1, 2, 2, 1, 3})
	pad()
	view(start, 0, 34963)
	start = b.Len()
	le([]uint32{0, 2, 3})
	view(start, 0, 34963)
	start = b.Len()
	le([]uint8{3, 2, 1})
	pad()
	view(start, 0, 34963)
	// View 7: inverse binds — identity, and a translation by (-1, 0, 0).
	start = b.Len()
	le([16]float32{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1})
	le([16]float32{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, -1, 0, 0, 1})
	view(start, 0, 0)
	// View 8: key times; views 9–12: translation, rotation, scale and cubic values.
	start = b.Len()
	le([]float32{0, 1, 2})
	view(start, 0, 0)
	start = b.Len()
	le([]float32{1, 0, 0, 3, 0, 0, 3, 2, 0})
	view(start, 0, 0)
	start = b.Len()
	r := float32(math.Sqrt(0.5))
	le([]float32{0, 0, 0, 1, 0, 0, r, r, 0, 0, 1, 0})
	view(start, 0, 0)
	start = b.Len()
	le([]float32{1, 1, 1, 2, 2, 2, 3, 3, 3})
	view(start, 0, 0)
	start = b.Len()
	// Each key: in-tangent, value, out-tangent (x only).
	le([]float32{0, 0, 0, 0, 0, 0, 4, 0, 0})
	le([]float32{-2, 0, 0, 2, 0, 0, 0, 0, 0})
	le([]float32{6, 0, 0, 2, 0, 0, 0, 0, 0})
	view(start, 0, 0)
	// Views 13–15, for KHR_animation_pointer: a texture's offsets, colours, a rotation.
	start = b.Len()
	le([]float32{0, 0, 0.5, 0.25, 1, 1})
	view(start, 0, 0)
	start = b.Len()
	le([]float32{1, 0, 0, 1, 0, 1, 0, 1, 0, 0, 1, 0.5})
	view(start, 0, 0)
	start = b.Len()
	le([]float32{0, 1, 2})
	view(start, 0, 0)
	// Views 16–17: a morph target's sparse index (u8) and its offset, moving vertex 3 by (0, 0, 2).
	start = b.Len()
	le(uint8(3))
	pad()
	view(start, 0, 0)
	start = b.Len()
	le([3]float32{0, 0, 2})
	view(start, 0, 0)
	// View 18: KHR_node_visibility's keys, unsigned bytes — shown, hidden, shown.
	start = b.Len()
	le([]uint8{1, 0, 1})
	pad()
	view(start, 0, 0)

	acc := func(v, offset, count int, ctype int, typ string, extra map[string]any) map[string]any {
		a := map[string]any{"bufferView": v, "byteOffset": offset, "count": count, "componentType": ctype, "type": typ}
		maps.Copy(a, extra)
		return a
	}
	accessors := []any{
		acc(0, 0, 4, 5126, "VEC3", map[string]any{"min": []any{0, 0, 0}, "max": []any{1, 1, 0}}),
		acc(0, 12, 4, 5123, "VEC2", map[string]any{"normalized": true}),
		acc(0, 16, 4, 5121, "VEC4", nil),
		acc(0, 20, 4, 5121, "VEC4", map[string]any{"normalized": true}),
		acc(1, 0, 4, 5126, "VEC3", map[string]any{"sparse": map[string]any{
			"count":   1,
			"indices": map[string]any{"bufferView": 2, "componentType": 5121},
			"values":  map[string]any{"bufferView": 3},
		}}),
		acc(4, 0, 6, 5123, "SCALAR", nil),
		acc(5, 0, 3, 5125, "SCALAR", nil),
		acc(6, 0, 3, 5121, "SCALAR", nil),
		acc(7, 0, 2, 5126, "MAT4", nil),
		acc(8, 0, 3, 5126, "SCALAR", map[string]any{"min": []any{0}, "max": []any{2}}),
		acc(9, 0, 3, 5126, "VEC3", nil),
		acc(10, 0, 3, 5126, "VEC4", nil),
		acc(11, 0, 3, 5126, "VEC3", nil),
		acc(12, 0, 9, 5126, "VEC3", nil),
		acc(13, 0, 3, 5126, "VEC2", nil),
		acc(14, 0, 3, 5126, "VEC4", nil),
		acc(15, 0, 3, 5126, "SCALAR", nil),
		// Sparse alone, no view: zeros, but for the one offset.
		map[string]any{"count": 4, "componentType": 5126, "type": "VEC3", "sparse": map[string]any{
			"count":   1,
			"indices": map[string]any{"bufferView": 16, "componentType": 5121},
			"values":  map[string]any{"bufferView": 17},
		}},
		acc(18, 0, 3, 5121, "SCALAR", nil),
	}
	pointer := func(sampler int, to string) map[string]any {
		return map[string]any{"sampler": sampler, "target": map[string]any{"path": "pointer", "extensions": map[string]any{
			"KHR_animation_pointer": map[string]any{"pointer": to},
		}}}
	}
	// EXT_lights_image_based's harmonics: nine triples, k, k + 0.5, k + 0.25.
	var irradiance []any
	for k := range 9 {
		irradiance = append(irradiance, []any{k, float64(k) + 0.5, float64(k) + 0.25})
	}
	attrs := map[string]any{"POSITION": 0, "TEXCOORD_0": 1, "JOINTS_0": 2, "WEIGHTS_0": 3, "NORMAL": 4}
	doc := map[string]any{
		"asset":              map[string]any{"version": "2.0"},
		"extensionsRequired": []any{"KHR_texture_transform", "KHR_animation_pointer", "KHR_lights_punctual", "KHR_node_visibility"},
		"scene":              0,
		"extensions": map[string]any{"KHR_lights_punctual": map[string]any{"lights": []any{
			map[string]any{"name": "torch", "type": "spot", "color": []any{1, 0.5, 0.25}, "intensity": 20, "range": 9,
				"spot": map[string]any{"innerConeAngle": 0.2, "outerConeAngle": 0.5}},
			map[string]any{"type": "directional"},
		}},
			"KHR_materials_variants": map[string]any{"variants": []any{
				map[string]any{"name": "dusk"}, map[string]any{"name": "dawn"}}},
			"EXT_lights_image_based": map[string]any{"lights": []any{map[string]any{
				"name": "sky", "rotation": []any{0, 0.6, 0, 0.8}, "intensity": 2, "specularImageSize": 1,
				"specularImages":         []any{[]any{0, 0, 0, 0, 0, 0}},
				"irradianceCoefficients": irradiance,
			}}},
		},
		"scenes": []any{map[string]any{"nodes": []any{0},
			"extensions": map[string]any{"EXT_lights_image_based": map[string]any{"light": 0}}},
			// A second scene, empty, for the viewer's --scene.
			map[string]any{"name": "bare", "nodes": []any{}}},
		"nodes": []any{
			map[string]any{"name": "root", "children": []any{1, 3}, "translation": []any{0, 1, 0}, "mesh": 0, "skin": 0,
				"extensions": map[string]any{"KHR_lights_punctual": map[string]any{"light": 1}}},
			map[string]any{"name": "j0", "children": []any{2}, "translation": []any{1, 0, 0}, "camera": 1},
			map[string]any{"name": "j1", "matrix": []any{2, 0, 0, 0, 0, 2, 0, 0, 0, 0, 2, 0, 0, 0, 3, 1},
				"extensions": map[string]any{"KHR_lights_punctual": map[string]any{"light": 0}}},
			map[string]any{"name": "spline", "camera": 0,
				"extensions": map[string]any{"KHR_node_visibility": map[string]any{"visible": false},
					// Three instances: translations and scales from the clip's keys, rotation the default.
					"EXT_mesh_gpu_instancing": map[string]any{"attributes": map[string]any{"TRANSLATION": 10, "SCALE": 12}}}},
		},
		"cameras": []any{
			map[string]any{"name": "eye", "type": "perspective",
				"perspective": map[string]any{"yfov": 0.5, "aspectRatio": 1.5, "znear": 0.1, "zfar": 50}},
			map[string]any{"type": "orthographic",
				"orthographic": map[string]any{"xmag": 2, "ymag": 3, "znear": 0.5, "zfar": 20}},
			map[string]any{"type": "perspective", "perspective": map[string]any{"yfov": 1, "znear": 0.2}},
		},
		"meshes": []any{map[string]any{"name": "body", "primitives": []any{
			map[string]any{"attributes": attrs, "indices": 5, "material": 0, "targets": []any{map[string]any{"POSITION": 17}}},
			map[string]any{"attributes": attrs, "indices": 6, "extensions": map[string]any{"KHR_materials_variants": map[string]any{
				"mappings": []any{map[string]any{"material": 0, "variants": []any{1}}}}}},
			map[string]any{"attributes": attrs, "indices": 7, "mode": 4},
		}, "weights": []any{0.25}}},
		"materials": []any{map[string]any{
			"pbrMetallicRoughness": map[string]any{
				"baseColorFactor": []any{0.5, 0.25, 1, 0.75},
				"metallicFactor":  0.2,
				"roughnessFactor": 0.6,
				"baseColorTexture": map[string]any{"index": 0, "extensions": map[string]any{
					"KHR_texture_transform": map[string]any{"offset": []any{0.1, 0.2}, "rotation": 0.5, "scale": []any{2, 3}},
				}},
			},
			"alphaMode":      "MASK",
			"alphaCutoff":    0.3,
			"doubleSided":    true,
			"emissiveFactor": []any{1, 0.5, 0},
			"extensions": map[string]any{
				"KHR_materials_emissive_strength": map[string]any{"emissiveStrength": 4},
				"KHR_materials_transmission":      map[string]any{"transmissionFactor": 0.5},
				"KHR_materials_ior":               map[string]any{"ior": 1.4},
				"KHR_materials_dispersion":        map[string]any{"dispersion": 4},
				"KHR_materials_volume": map[string]any{
					"thicknessFactor": 0.3, "attenuationColor": []any{0.5, 0.6, 0.7}, "attenuationDistance": 2,
				},
				"KHR_materials_clearcoat": map[string]any{
					"clearcoatFactor": 0.3, "clearcoatNormalTexture": map[string]any{"index": 0, "scale": 2},
				},
				"KHR_materials_sheen": map[string]any{
					"sheenColorFactor": []any{0.1, 0.2, 0.3}, "sheenRoughnessFactor": 0.4,
					"sheenColorTexture": map[string]any{"index": 0},
				},
				"KHR_materials_specular": map[string]any{"specularFactor": 0.5, "specularColorFactor": []any{0.9, 0.8, 0.7}},
				"KHR_materials_anisotropy": map[string]any{
					"anisotropyStrength": 0.6, "anisotropyRotation": 0.7,
					"anisotropyTexture": map[string]any{"index": 0, "texCoord": 1},
				},
				"KHR_materials_iridescence": map[string]any{
					"iridescenceFactor": 0.8, "iridescenceIor": 1.6, "iridescenceThicknessMaximum": 500,
				},
				"KHR_materials_diffuse_transmission": map[string]any{
					"diffuseTransmissionFactor": 0.25, "diffuseTransmissionColorFactor": []any{0.5, 1, 0.5},
				},
				"KHR_materials_volume_scatter": map[string]any{"multiscatterColorFactor": []any{0.2, 0.5, 0.6}},
			},
		},
			// Specular-glossiness, in place of metallic-roughness.
			map[string]any{"extensions": map[string]any{"KHR_materials_pbrSpecularGlossiness": map[string]any{
				"diffuseFactor": []any{0.5, 0.5, 0.25, 1}, "diffuseTexture": map[string]any{"index": 0},
				"specularFactor": []any{0.1, 0.2, 0.3}, "glossinessFactor": 0.7,
				"specularGlossinessTexture": map[string]any{"index": 0},
			}}}},
		"textures": []any{map[string]any{"source": 0, "sampler": 0}},
		"samplers": []any{map[string]any{"magFilter": 9728, "minFilter": 9987, "wrapS": 33071, "wrapT": 33648}},
		"skins":    []any{map[string]any{"joints": []any{1, 2}, "inverseBindMatrices": 8}},
		"animations": []any{map[string]any{
			"name": "walk",
			"samplers": []any{
				map[string]any{"input": 9, "output": 10},
				map[string]any{"input": 9, "output": 11},
				map[string]any{"input": 9, "output": 12, "interpolation": "STEP"},
				map[string]any{"input": 9, "output": 13, "interpolation": "CUBICSPLINE"},
				map[string]any{"input": 9, "output": 14},
				map[string]any{"input": 9, "output": 15},
				map[string]any{"input": 9, "output": 16},
				map[string]any{"input": 9, "output": 18, "interpolation": "STEP"},
			},
			"channels": []any{
				map[string]any{"sampler": 0, "target": map[string]any{"node": 1, "path": "translation"}},
				map[string]any{"sampler": 1, "target": map[string]any{"node": 3, "path": "rotation"}},
				map[string]any{"sampler": 2, "target": map[string]any{"node": 1, "path": "scale"}},
				map[string]any{"sampler": 3, "target": map[string]any{"node": 3, "path": "translation"}},
				pointer(4, "/materials/0/pbrMetallicRoughness/baseColorTexture/extensions/KHR_texture_transform/offset"),
				pointer(5, "/materials/0/pbrMetallicRoughness/baseColorFactor"),
				pointer(6, "/materials/0/emissiveTexture/extensions/KHR_texture_transform/rotation"),
				pointer(4, "/materials/0/extensions/KHR_materials_sheen/sheenColorTexture/extensions/KHR_texture_transform/offset"),
				pointer(2, "/nodes/3/scale"),
				pointer(4, "/materials/0/extensions/KHR_materials_dispersion/dispersion"),
				map[string]any{"sampler": 6, "target": map[string]any{"node": 0, "path": "weights"}},
				pointer(7, "/nodes/1/extensions/KHR_node_visibility/visible"),
			},
		}},
		"accessors":   accessors,
		"bufferViews": views,
	}
	return b.Bytes(), doc
}

// fixtureGLB is gltfFixture's model as a GLB, with image after the geometry in its buffer.
func fixtureGLB(image []byte) []byte {
	return fixtureGLBWith(image, func(map[string]any) {})
}

// fixtureGLBWith is fixtureGLB with change made to its document first.
func fixtureGLBWith(image []byte, change func(map[string]any)) []byte {
	bin, doc := gltfFixture()
	glbBin := append(append([]byte{}, bin...), image...)
	return makeGLB(gltfWith(doc, func(d map[string]any) {
		change(d)
		d["buffers"] = []any{map[string]any{"byteLength": len(glbBin)}}
		d["bufferViews"] = append(d["bufferViews"].([]any), map[string]any{"buffer": 0, "byteOffset": len(bin), "byteLength": len(image)})
		d["images"] = []any{map[string]any{"bufferView": len(d["bufferViews"].([]any)) - 1, "mimeType": "image/png"}}
	}), glbBin)
}

// gltfWith is doc, copied, with change made to the copy, as JSON.
func gltfWith(doc map[string]any, change func(map[string]any)) []byte {
	raw, _ := json.Marshal(doc)
	var d map[string]any
	json.Unmarshal(raw, &d)
	change(d)
	out, _ := json.Marshal(d)
	return out
}

// makeGLB is a GLB of a JSON chunk and a binary one, each padded to four bytes.
func makeGLB(doc, bin []byte) []byte {
	for len(doc)%4 != 0 {
		doc = append(doc, ' ')
	}
	for len(bin)%4 != 0 {
		bin = append(bin, 0)
	}
	var b bytes.Buffer
	le := func(v any) { binary.Write(&b, binary.LittleEndian, v) }
	le([]uint32{0x46546C67, 2, uint32(12 + 8 + len(doc) + 8 + len(bin))})
	le([]uint32{uint32(len(doc)), 0x4E4F534A})
	b.Write(doc)
	le([]uint32{uint32(len(bin)), 0x004E4942})
	b.Write(bin)
	return b.Bytes()
}

// Primitive.listed spells each of glTF's seven modes out as a list, on MeshPrimitiveModes'
// indices (a hexagon round vertex 0): line strips and loops as segments, a loop's last back to
// its first; triangle strips and fans as triangles, a strip's every other one turned round so
// all are wound alike; the lists as they are.
func TestRun_GltfListsEveryPrimitiveMode(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	src := filepath.Join(t.TempDir(), "main.lyra")
	program := `module main

import std.gltf.{ Primitive }
import std.math.{ Vec3 }

let main = () -> u8 => {
  let modes: [][]u32 = [
    [0, 1, 2, 3, 4, 5, 6],
    [0, 1, 0, 2, 0, 3, 0, 4, 0, 5, 0, 6],
    [0, 1, 2, 3, 4, 5, 6],
    [0, 1, 2, 3, 4, 5, 6],
    [0, 1, 2, 0, 2, 3],
    [2, 3, 1, 4, 6, 5],
    [0, 1, 2, 3, 4, 5, 6, 1],
    [0, 1],
  ]
  for mode in 0..<modes.len() {
    let p = Primitive {
      mode: mode,
      positions: [],
      normals: [],
      tangents: [],
      uv0: [],
      uv1: [],
      colors: [],
      joints: [],
      weights: [],
      indices: modes[mode],
      material: -1,
      min: Vec3.zero(),
      max: Vec3.zero(),
    }
    let l = p.listed()
    var out: []string = []
    for i in l.indices { out.push("${i}") }
    println("${mode} as ${l.mode}: ${out.join(" ")}")
  }
  0
}
`
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := captureRun(t, "run", src)
	if code != 0 {
		t.Fatalf("exit %d\nstderr: %s", code, stderr)
	}
	want := strings.Join([]string{
		"0 as 0: 0 1 2 3 4 5 6",
		"1 as 1: 0 1 0 2 0 3 0 4 0 5 0 6",
		"2 as 1: 0 1 1 2 2 3 3 4 4 5 5 6 6 0",
		"3 as 1: 0 1 1 2 2 3 3 4 4 5 5 6",
		"4 as 4: 0 1 2 0 2 3",
		"5 as 4: 2 3 1 1 3 4 1 4 6 6 4 5",
		"6 as 4: 0 1 2 0 2 3 0 3 4 0 4 5 0 5 6 0 6 1",
		// A mode glTF does not name is left as it is.
		"7 as 7: 0 1",
	}, "\n")
	if got := strings.TrimSpace(stdout); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// examples/gpu3d/viewer.lyra checks gltfFixture's model — its rest pose and the middle of its
// clip drawn, framed at the size it is meant to be — and draws it into a PNG at the reference
// view: the reference's background at the corners, the model in the middle; and lit by an
// environment map, which is drawn behind it, and exposed two stops down; and through the
// file's own camera. Its material
// glows (emissive (1, 0.5, 0) at strength 4): the bloom lights background round the model
// that, at strength 1, is the background. Skipped where SDL
// finds no window or no GPU (Metal or Vulkan) to draw with, as on CI.
func TestRun_Gpu3dViewerChecksAndShoots(t *testing.T) {
	t.Parallel()
	skipWithoutSDL3(t)
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	dir := t.TempDir()
	bin := filepath.Join(dir, "viewer")
	if _, stderr, code := captureRunUnoptimized(t, "build", "-o", bin, filepath.Join(root, "examples", "gpu3d", "viewer.lyra")); code != 0 {
		t.Fatalf("building exited %d\nstderr: %s", code, stderr)
	}
	model := filepath.Join(dir, "model.glb")
	if err := os.WriteFile(model, fixtureGLB([]byte("not a PNG")), 0o644); err != nil {
		t.Fatal(err)
	}
	printed, err := command(t, bin, "--check", model).CombinedOutput()
	if strings.HasPrefix(string(printed), "skipped:") {
		t.Skip(strings.TrimSpace(string(printed)))
	}
	if err != nil {
		t.Fatalf("--check: %v\n%s", err, printed)
	}
	for _, line := range []string{
		"1 meshes (3 primitives, 4 triangles), 2 materials, 1 images, 1 skins, 1 clips, 2 lights, 3 cameras",
		"ok    framed to size FIT",
		"ok    the rest pose draws something",
		"ok      its middle draws something",
		"2 scenes, showing 0, which N steps through",
	} {
		if !strings.Contains(string(printed), line) {
			t.Errorf("--check printed no %q:\n%s", line, printed)
		}
	}

	shot := filepath.Join(dir, "shot.png")
	if printed, err := command(t, bin, "--shot", shot, model).CombinedOutput(); err != nil {
		t.Fatalf("--shot: %v\n%s", err, printed)
	}
	f, err := os.Open(shot)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	frame, err := png.Decode(f)
	if err != nil {
		t.Fatalf("the shot is not a PNG: %v", err)
	}
	if b := frame.Bounds(); b.Dx() != 800 || b.Dy() != 600 {
		t.Fatalf("the shot is %d × %d, not 800 × 600", b.Dx(), b.Dy())
	}
	background := [3]int{236, 238, 242}
	for _, p := range [][2]int{{0, 0}, {799, 0}, {0, 599}, {799, 599}} {
		if c := rgbAt(frame, p[0], p[1]); !near(c, background, 1) {
			t.Errorf("the corner %v is %v, not the background", p, c)
		}
	}
	drawn := 0
	for y := 200; y < 400; y++ {
		for x := 300; x < 500; x++ {
			if !near(rgbAt(frame, x, y), background, 8) {
				drawn++
			}
		}
	}
	if drawn < 2000 {
		t.Errorf("only %d of the middle's pixels are not the background", drawn)
	}

	// The file's second scene (`--scene 1`) holds nothing: the frame is the background alone.
	bare := filepath.Join(dir, "bare.png")
	if printed, err := command(t, bin, "--shot", bare, model, "--scene", "1").CombinedOutput(); err != nil {
		t.Fatalf("--shot --scene: %v\n%s", err, printed)
	}
	if b, err := os.Open(bare); err != nil {
		t.Fatal(err)
	} else {
		defer b.Close()
		bareFrame, err := png.Decode(b)
		if err != nil {
			t.Fatalf("the bare shot is not a PNG: %v", err)
		}
		for y := 200; y < 400; y += 10 {
			for x := 300; x < 500; x += 10 {
				if c := rgbAt(bareFrame, x, y); !near(c, background, 8) {
					t.Fatalf("scene 1 is empty, but (%d, %d) is %v, not the background", x, y, c)
				}
			}
		}
	}

	// The camera moved right by a model's width (FIT), the model is drawn to the left: about
	// 345 pixels at its depth, so its drawn pixels' middle moves well over 200.
	moved := filepath.Join(dir, "moved.png")
	if printed, err := command(t, bin, "--shot", moved, model, "--right", "2.5").CombinedOutput(); err != nil {
		t.Fatalf("--shot --right: %v\n%s", err, printed)
	}
	g, err := os.Open(moved)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	movedFrame, err := png.Decode(g)
	if err != nil {
		t.Fatalf("the moved shot is not a PNG: %v", err)
	}
	middleX := func(img image.Image) float64 {
		sum, n := 0, 0
		for y := 0; y < 600; y++ {
			for x := 0; x < 800; x++ {
				if !near(rgbAt(img, x, y), background, 8) {
					sum += x
					n++
				}
			}
		}
		if n == 0 {
			return -1
		}
		return float64(sum) / float64(n)
	}
	if before, after := middleX(frame), middleX(movedFrame); after < 0 || before-after < 200 {
		t.Errorf("moving the camera right moved the model's middle from x %.0f to %.0f, not 200 or more left", before, after)
	}
	// Through the file's first camera (`--camera 0`), the frame is another than the viewer's.
	through := filepath.Join(dir, "through.png")
	if printed, err := command(t, bin, "--shot", through, model, "--camera", "0").CombinedOutput(); err != nil {
		t.Fatalf("--shot --camera: %v\n%s", err, printed)
	}
	a, err := os.ReadFile(shot)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(through)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a, b) {
		t.Errorf("the shot through the file's camera is the viewer camera's")
	}

	// Lit by an environment (`--env-lit`) — a 16 × 8 panorama, blue above the horizon and red
	// below — the environment is drawn behind the model: the top corners look up into the blue,
	// the bottom ones down into the red, and neither is the background.
	env := filepath.Join(dir, "env.hdr")
	hdr := []byte("#?RADIANCE\nFORMAT=32-bit_rle_rgbe\n\n-Y 8 +X 16\n")
	for y := range 8 {
		for range 16 {
			if y < 4 {
				hdr = append(hdr, 40, 80, 200, 128)
			} else {
				hdr = append(hdr, 180, 30, 20, 128)
			}
		}
	}
	if err := os.WriteFile(env, hdr, 0o644); err != nil {
		t.Fatal(err)
	}
	lit := filepath.Join(dir, "lit.png")
	if printed, err := command(t, bin, "--shot", lit, model, "--env-lit", "--env", env).CombinedOutput(); err != nil {
		t.Fatalf("--shot --env-lit: %v\n%s", err, printed)
	}
	h, err := os.Open(lit)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	litFrame, err := png.Decode(h)
	if err != nil {
		t.Fatalf("the environment-lit shot is not a PNG: %v", err)
	}
	for _, p := range [][2]int{{0, 0}, {799, 0}} {
		if c := rgbAt(litFrame, p[0], p[1]); c[2] <= c[0]+40 {
			t.Errorf("the top corner %v is %v, not the environment's blue", p, c)
		}
	}
	for _, p := range [][2]int{{0, 599}, {799, 599}} {
		if c := rgbAt(litFrame, p[0], p[1]); c[0] <= c[2]+40 {
			t.Errorf("the bottom corner %v is %v, not the environment's red", p, c)
		}
	}
	// Two stops down from the environment's own exposure, its backdrop is darker.
	darker := filepath.Join(dir, "darker.png")
	if printed, err := command(t, bin, "--shot", darker, model, "--env-lit", "--env", env, "--exposure", "-2").CombinedOutput(); err != nil {
		t.Fatalf("--shot --exposure: %v\n%s", err, printed)
	}
	k, err := os.Open(darker)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	darkerFrame, err := png.Decode(k)
	if err != nil {
		t.Fatalf("the darker shot is not a PNG: %v", err)
	}
	if a, b := rgbAt(litFrame, 0, 0), rgbAt(darkerFrame, 0, 0); b[2]+20 > a[2] {
		t.Errorf("two stops down, the top corner is %v, not darker than %v", b, a)
	}

	// A file's own environment (EXT_lights_image_based) lights it in place of `--env`'s: a cube
	// map of RGBD faces (alpha 128, so each colour doubled), sky blue above the horizon and red
	// below, each face stored upside down as the extension has it — so the top corners must look
	// up into the blue. Its first level 4 pixels a side, its second 2.
	face := func(side int, top, bottom [3]uint8) string {
		img := image.NewNRGBA(image.Rect(0, 0, side, side))
		for y := range side {
			for x := range side {
				// Upside down: the top of the face in its last rows.
				c := bottom
				if y >= side/2 {
					c = top
				}
				img.SetNRGBA(x, y, color.NRGBA{c[0], c[1], c[2], 128})
			}
		}
		var b bytes.Buffer
		png.Encode(&b, img)
		return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
	}
	blue, red := [3]uint8{40, 90, 200}, [3]uint8{200, 40, 30}
	var faceImages []any
	var levels []any
	for _, side := range []int{4, 2} {
		var faces []any
		for f := range 6 {
			top, bottom := blue, red
			if f == 2 {
				bottom = blue // +Y: all sky
			} else if f == 3 {
				top = red // -Y: all ground
			}
			faces = append(faces, len(faceImages))
			faceImages = append(faceImages, map[string]any{"uri": face(side, top, bottom)})
		}
		levels = append(levels, faces)
	}
	fixBin, fixDoc := gltfFixture()
	carrying := filepath.Join(dir, "carrying.gltf")
	if err := os.WriteFile(carrying, gltfWith(fixDoc, func(d map[string]any) {
		d["buffers"] = []any{map[string]any{"byteLength": len(fixBin), "uri": "data:application/octet-stream;base64," + base64.StdEncoding.EncodeToString(fixBin)}}
		d["images"] = append([]any{map[string]any{"uri": face(1, blue, blue)}}, faceImages...)
		for _, l := range levels {
			for i := range l.([]any) {
				l.([]any)[i] = l.([]any)[i].(int) + 1
			}
		}
		light := d["extensions"].(map[string]any)["EXT_lights_image_based"].(map[string]any)["lights"].([]any)[0].(map[string]any)
		light["specularImageSize"] = 4
		light["specularImages"] = levels
		light["rotation"] = []any{0, 0, 0, 1}
		light["intensity"] = 1
	}), 0o644); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(dir, "own.png")
	printed, err = command(t, bin, "--shot", own, carrying, "--env-lit", "--env", env).CombinedOutput()
	if err != nil {
		t.Fatalf("--shot --env-lit with its own environment: %v\n%s", err, printed)
	}
	if strings.Contains(string(printed), "not used") {
		t.Errorf("its own environment was not used:\n%s", printed)
	}
	o, err := os.Open(own)
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	ownFrame, err := png.Decode(o)
	if err != nil {
		t.Fatalf("the shot by its own environment is not a PNG: %v", err)
	}
	for _, p := range [][2]int{{0, 0}, {799, 0}} {
		if c := rgbAt(ownFrame, p[0], p[1]); c[2] <= c[0]+40 {
			t.Errorf("by its own environment, the top corner %v is %v, not its sky's blue", p, c)
		}
	}
	for _, p := range [][2]int{{0, 599}, {799, 599}} {
		if c := rgbAt(ownFrame, p[0], p[1]); c[0] <= c[2]+40 {
			t.Errorf("by its own environment, the bottom corner %v is %v, not its ground's red", p, c)
		}
	}
	// The same panorama's sky as the HDR's, but not the same light: not the HDR's frame.
	if a, b := rgbAt(litFrame, 0, 0), rgbAt(ownFrame, 0, 0); a == b {
		t.Errorf("the shot by its own environment has the HDR's corner %v", a)
	}

	// At emissive strength 1 nothing is brighter than the screen shows, so nothing glows: the
	// pixels that are background then and not in the first shot are the bloom's.
	dim := filepath.Join(dir, "dim.glb")
	if err := os.WriteFile(dim, fixtureGLBWith([]byte("not a PNG"), func(d map[string]any) {
		ext := d["materials"].([]any)[0].(map[string]any)["extensions"].(map[string]any)
		ext["KHR_materials_emissive_strength"] = map[string]any{"emissiveStrength": 1}
	}), 0o644); err != nil {
		t.Fatal(err)
	}
	unlit := filepath.Join(dir, "unglowing.png")
	if printed, err := command(t, bin, "--shot", unlit, dim).CombinedOutput(); err != nil {
		t.Fatalf("--shot at strength 1: %v\n%s", err, printed)
	}
	u, err := os.Open(unlit)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	unglowing, err := png.Decode(u)
	if err != nil {
		t.Fatalf("the shot at strength 1 is not a PNG: %v", err)
	}
	glowing := 0
	for y := 0; y < 600; y++ {
		for x := 0; x < 800; x++ {
			if near(rgbAt(unglowing, x, y), background, 1) && !near(rgbAt(frame, x, y), background, 3) {
				glowing++
			}
		}
	}
	if glowing < 500 {
		t.Errorf("only %d background pixels round the glowing model are lit by its bloom", glowing)
	}

	// A one-sided square facing the camera, and the same square on a node scaled -1 in x: the
	// mirror turns its winding clockwise, which glTF then counts as its front, so it is drawn
	// (not culled) and lit as the plain one is (not as its back).
	plain, mirrored := quadShot(t, bin, dir, "plain", []any{1, 1, 1}), quadShot(t, bin, dir, "mirrored", []any{-1, 1, 1})
	if a := rgbAt(mirrored, 400, 300); near(a, background, 8) {
		t.Errorf("the mirrored square was culled: its middle is the background %v", a)
	} else if b := rgbAt(plain, 400, 300); !near(a, b, 6) {
		t.Errorf("the mirrored square's middle is %v, the plain one's %v: not lit alike", a, b)
	}
}

// A shot, head on, of a one-sided 2 × 2 square facing +Z (wound counter-clockwise seen from
// there) on a node of scale `scale`.
func quadShot(t *testing.T, bin, dir, name string, scale []any) image.Image {
	t.Helper()
	var buf bytes.Buffer
	for _, v := range []float32{-1, -1, 0, 1, -1, 0, 1, 1, 0, -1, 1, 0, 0, 0, 1, 0, 0, 1, 0, 0, 1, 0, 0, 1} {
		binary.Write(&buf, binary.LittleEndian, v)
	}
	for _, i := range []uint16{0, 1, 2, 0, 2, 3} {
		binary.Write(&buf, binary.LittleEndian, i)
	}
	data := buf.Bytes()
	doc := map[string]any{
		"asset":  map[string]any{"version": "2.0"},
		"scene":  0,
		"scenes": []any{map[string]any{"nodes": []any{0}}},
		"nodes":  []any{map[string]any{"mesh": 0, "scale": scale}},
		"meshes": []any{map[string]any{"primitives": []any{map[string]any{
			"attributes": map[string]any{"POSITION": 0, "NORMAL": 1}, "indices": 2}}}},
		"buffers": []any{map[string]any{"byteLength": len(data),
			"uri": "data:application/octet-stream;base64," + base64.StdEncoding.EncodeToString(data)}},
		"bufferViews": []any{
			map[string]any{"buffer": 0, "byteOffset": 0, "byteLength": 48},
			map[string]any{"buffer": 0, "byteOffset": 48, "byteLength": 48},
			map[string]any{"buffer": 0, "byteOffset": 96, "byteLength": 12},
		},
		"accessors": []any{
			map[string]any{"bufferView": 0, "componentType": 5126, "count": 4, "type": "VEC3",
				"min": []any{-1, -1, 0}, "max": []any{1, 1, 0}},
			map[string]any{"bufferView": 1, "componentType": 5126, "count": 4, "type": "VEC3"},
			map[string]any{"bufferView": 2, "componentType": 5123, "count": 6, "type": "SCALAR"},
		},
	}
	text, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	model := filepath.Join(dir, name+".gltf")
	if err := os.WriteFile(model, text, 0o644); err != nil {
		t.Fatal(err)
	}
	shot := filepath.Join(dir, name+".png")
	if printed, err := command(t, bin, "--shot", shot, model, "--yaw", "0", "--pitch", "0").CombinedOutput(); err != nil {
		t.Fatalf("--shot %s: %v\n%s", name, err, printed)
	}
	f, err := os.Open(shot)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatalf("the %s shot is not a PNG: %v", name, err)
	}
	return img
}
