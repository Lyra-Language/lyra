package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// dracoQuad is a unit square of two triangles — corners (0,0,0), (1,0,0), (1,1,0), (0,1,0),
// faces 1 2 3 and 1 3 4 — as `draco_encoder -qp 0 -cl 0` writes it from an OBJ: positions
// unquantized and the encoding sequential, so the points come back in the order written.
var dracoQuad = []byte{68, 82, 65, 67, 79, 2, 2, 1, 0, 0, 0, 2, 4, 1, 0, 1, 2, 0, 2, 3, 1, 1,
	0, 9, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 128, 63, 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 128, 63, 0, 0, 128, 63, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 128, 63, 0, 0, 0, 0}

// `bindings.draco` decodes a Draco mesh — its corners, its positions, nothing for an id it
// lacks, rubbish refused — and `std.gltf`'s `read_gltf_with` opens a file whose primitive is
// `KHR_draco_mesh_compression`, which `read_gltf` alone refuses (the extension is required).
// Needs Draco and `build/lib/liblyra-draco` (`./build.sh`); the stub built without Draco
// decodes nothing.
func TestRun_DracoMeshesDecode(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	shared := "liblyra-draco" + sharedSuffix()
	if !archiveRunsHere(filepath.Join(root, "build", "lib", shared)) {
		t.Skip("no build/lib/" + shared + ": install Draco and run ./build.sh")
	}
	// The build directory as the install it is: its `lib/` holds the shared library, so lyrac
	// links it and adds the rpath a program finds it by, as it does for the viewer.
	setenv(t, "LYRA_STD", filepath.Join(root, "build"))
	dir := t.TempDir()
	doc := map[string]any{
		"asset":              map[string]any{"version": "2.0"},
		"extensionsUsed":     []any{"KHR_draco_mesh_compression"},
		"extensionsRequired": []any{"KHR_draco_mesh_compression"},
		"buffers": []any{map[string]any{"byteLength": len(dracoQuad),
			"uri": "data:application/octet-stream;base64," + base64.StdEncoding.EncodeToString(dracoQuad)}},
		"bufferViews": []any{map[string]any{"buffer": 0, "byteLength": len(dracoQuad)}},
		"accessors": []any{
			map[string]any{"componentType": 5125, "count": 6, "type": "SCALAR"},
			map[string]any{"componentType": 5126, "count": 4, "type": "VEC3",
				"min": []any{0, 0, 0}, "max": []any{1, 1, 0}},
		},
		"meshes": []any{map[string]any{"primitives": []any{map[string]any{
			"indices":    0,
			"attributes": map[string]any{"POSITION": 1},
			"extensions": map[string]any{"KHR_draco_mesh_compression": map[string]any{
				"bufferView": 0, "attributes": map[string]any{"POSITION": 0}}},
		}}}},
		"nodes":  []any{map[string]any{"mesh": 0}},
		"scenes": []any{map[string]any{"nodes": []any{0}}},
	}
	text, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "quad.gltf"), text, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "quad.drc"), dracoQuad, 0o644); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.io.{ read_bytes }
import std.gltf.{ read_gltf, read_gltf_with }
import bindings.draco.{ decode_draco }

let main = () -> u8 => {
  let dir = program_args()[1]
  let Some(bytes) = read_bytes("${dir}/quad.drc") else { return 1 }
  let Some(mesh) = decode_draco(bytes, [0, 7], [false, false]) else { return 2 }
  println("indices ${ints(mesh.indices)}")
  println("positions ${floats(mesh.attributes[0])}")
  println("missing ${mesh.attributes[1].len()}")
  let rubbish = "this is not a draco mesh".encode_utf8()
  println("rubbish ${decode_draco(rubbish, [0], [false]).is_some()}")
  match read_gltf("${dir}/quad.gltf") {
    Ok(_) => println("read without draco"),
    Err(e) => println("refused: ${e}"),
  }
  match read_gltf_with("${dir}/quad.gltf", decode_draco) {
    Ok(model) => {
      let p = model.meshes[0].primitives[0]
      println("model ${ints(p.indices)} ${floats(p.positions)}")
    },
    Err(e) => println("not read: ${e}"),
  }
  0
}

let ints = pure (xs: []u32) -> string => {
  var out = ""
  for x in xs { out = if out == "" { "${x}" } else { "${out} ${x}" } }
  out
}

let floats = pure (xs: []f32) -> string => {
  var out = ""
  for x in xs { out = if out == "" { "${x}" } else { "${out} ${x}" } }
  out
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := captureRun(t, "run", src, "--", dir)
	if code != 0 {
		t.Fatalf("exit %d; stdout: %s; stderr: %s", code, stdout, stderr)
	}
	want := []string{
		"indices 0 1 2 0 2 3",
		"positions 0 0 0 1 0 0 1 1 0 0 1 0",
		"missing 0",
		"rubbish false",
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if len(lines) != 6 {
		t.Fatalf("want six lines, got %q", stdout)
	}
	for k, w := range want {
		if lines[k] != w {
			t.Errorf("line %d = %q; want %q", k+1, lines[k], w)
		}
	}
	if !strings.HasPrefix(lines[4], "refused: ") || !strings.Contains(lines[4], "KHR_draco_mesh_compression") {
		t.Errorf("read_gltf without a decoder: %q; want it refused for the extension", lines[4])
	}
	if lines[5] != "model 0 1 2 0 2 3 "+strings.TrimPrefix(want[1], "positions ") {
		t.Errorf("read_gltf_with: %q", lines[5])
	}
}
