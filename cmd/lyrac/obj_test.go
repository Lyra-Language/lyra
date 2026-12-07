package main

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// std.obj reads an OBJ into a std.gltf model: faces gathered by material in the order first
// used, whatever object they are in; a pentagon a fan of three triangles; negative indices
// counting back; a corner named twice one vertex, the same position with another texture
// coordinate another; texture coordinates flipped upright; a group with no normals given
// none. Its MTL's colour, `d` and `Tr` (blended below 1), `Ke`, `Ns` by Blinn-Phong's match,
// `Pr`/`Pm`, and a map's file after its options, read beside it. A material file that is
// not there leaves the faces in the default material, and a file with no faces is refused.
func TestRun_ObjReadsFacesAndMaterials(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("look.mtl", `# two materials
newmtl shiny
Kd 0.5 0.25 1
Ns 98
Ke 0.1 0.2 0.3
map_Kd -bm 1.0 -o 0 0 my tex.png
newmtl glass
Kd 1 1 1
Tr 0.25
Pr 0.4
Pm 0.9
`)
	write("my tex.png", "\x89PNG pretend")
	model := write("model.obj", `mtllib look.mtl
o first
v 0 0 0
v 1 0 0
v 1 1 0
v 0.5 2 0
v 0 1 0
vt 0 0
vt 1 0
vt 1 1
vt 0.5 1
vt 0 1
vt 0.25 0.75
vn 0 0 1
usemtl shiny
f 1/1/1 2/2/1 3/3/1 4/4/1 5/5/1
usemtl glass
f -5 -4 -3
o second
usemtl shiny
f 1/6/1 3/3/1 5/5/1
`)
	noMtl := write("lonely.obj", "mtllib gone.mtl\nv 0 0 0\nv 1 0 0\nv 0 1 0\nusemtl shiny\nf 1 2 3\n")
	empty := write("empty.obj", "v 0 0 0\n# nothing else\n")

	program := `import std.obj.{ read_obj }
import std.gltf.{ Model, Opaque, Mask, Blend }

let main = () => {
  for path in [MODEL, LONELY, EMPTY, NOWHERE] {
    match read_obj(path) {
      Ok(m) => report(m),
      Err(why) => println("error: ${why}"),
    }
  }
}

let report = (m: Model) -> void => {
  let mesh = m.meshes[0]
  println("${mesh.name}: ${mesh.primitives.len()} primitives, ${m.materials.len()} materials, ${m.images.len()} images, ${m.nodes.len()} node")
  for p in mesh.primitives {
    println("material ${p.material} indices ${ints(p.indices)}")
    println("  positions ${floats(p.positions)}")
    println("  uv ${floats(p.uv0)}")
    println("  normals ${p.normals.len() / 3}")
  }
  for mat in m.materials {
    let alpha = match mat.alpha_mode {
      Opaque => "opaque",
      Mask => "mask",
      Blend => "blend",
    }
    println("${mat.name}: ${floats(mat.base_color.slice(0, 4))} ${alpha} metallic ${f(mat.metallic)} roughness ${f(mat.roughness)} emissive ${f(mat.emissive.x)} ${f(mat.emissive.y)} ${f(mat.emissive.z)} texture ${mat.base_color_texture.texture}")
  }
  for im in m.images {
    println("image ${im.name} ${im.mime} ${im.bytes.len()} bytes")
  }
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
`
	for name, path := range map[string]string{"MODEL": model, "LONELY": noMtl, "EMPTY": empty, "NOWHERE": filepath.Join(dir, "nowhere.obj")} {
		program = strings.ReplaceAll(program, name, `"`+path+`"`)
	}
	src := write("main.lyra", program)
	stdout, stderr, code := captureRun(t, "run", src)
	if code != 0 {
		t.Fatalf("exit %d\nstderr: %s", code, stderr)
	}
	want := []string{
		"model: 2 primitives, 2 materials, 1 images, 1 node",
		// The pentagon's fan (0 1 2, 0 2 3, 0 3 4) and the second object's triangle: corner
		// 1/6/1 is position 1 with another uv, a new vertex; 3/3/1 and 5/5/1 are reused.
		"material 0 indices 0 1 2 0 2 3 0 3 4 5 2 4",
		"  positions 0.000 0.000 0.000 1.000 0.000 0.000 1.000 1.000 0.000 0.500 2.000 0.000 0.000 1.000 0.000 0.000 0.000 0.000",
		"  uv 0.000 1.000 1.000 1.000 1.000 0.000 0.500 0.000 0.000 0.000 0.250 0.250",
		"  normals 6",
		// -5 -4 -3 of five positions: 1, 2, 3. No texture coordinates, no normals.
		"material 1 indices 0 1 2",
		"  positions 0.000 0.000 0.000 1.000 0.000 0.000 1.000 1.000 0.000",
		"  uv ",
		"  normals 0",
		"shiny: 0.500 0.250 1.000 1.000 opaque metallic 0.000 roughness " + fx(math.Sqrt(2.0/100)) + " emissive 0.100 0.200 0.300 texture 0",
		"glass: 1.000 1.000 1.000 0.750 blend metallic 0.900 roughness 0.400 emissive 0.000 0.000 0.000 texture -1",
		"image my tex.png image/png 12 bytes",
		"lonely: 1 primitives, 0 materials, 0 images, 1 node",
		"material -1 indices 0 1 2",
		"  positions 0.000 0.000 0.000 1.000 0.000 0.000 0.000 1.000 0.000",
		"  uv ",
		"  normals 0",
		"error: " + empty + " has no faces",
		"error: cannot read " + filepath.Join(dir, "nowhere.obj"),
	}
	got := strings.Split(strings.TrimRight(stdout, "\n"), "\n")
	for i := 0; i < len(want) || i < len(got); i++ {
		var g, w string
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if g != w {
			t.Errorf("line %d:\n got %q\nwant %q", i+1, g, w)
		}
	}
}
