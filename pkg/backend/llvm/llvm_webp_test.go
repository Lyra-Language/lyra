package llvm

import (
	"strings"
	"testing"
)

// `bindings/webp.lyra` decodes a WebP with libwebp, for glTF's `EXT_texture_webp`
// (SheenWoodLeatherSofa's textures are WebP alone, with no fallback).
//
// The fixture is a 16x8 lossless WebP, opaque red on the left half and blue at half alpha on
// the right, written into the program as its 46 bytes. Lossless, so the pixels are checked
// exactly — alpha included, which WebP keeps and JPEG has not.
func TestExec_WebpDecode(t *testing.T) {
	t.Parallel()
	webpDir := pkgConfigLibDir(t, "libwebp")
	src := `
module main
import bindings.webp.{ decode_webp, is_webp }
let main = () -> void => {
  let raw: []u8 = [82, 73, 70, 70, 38, 0, 0, 0, 87, 69, 66, 80, 86, 80, 56, 76, 25, 0, 0, 0,
    47, 15, 192, 1, 16, 15, 16, 251, 63, 255, 15, 252, 143, 10, 98, 193, 100, 254, 210, 157,
    41, 68, 244, 63, 116, 0]
  println("is webp ${is_webp(raw)}")
  match decode_webp(raw) {
    Some(img) => {
      // Row 3, a pixel inside each half; four bytes to a pixel.
      let left = 4 * (3 * i64(img.width) + 2)
      let right = 4 * (3 * i64(img.width) + 13)
      println("${img.width} ${img.height} ${img.pixels.len()}")
      println("${img.pixels[left]} ${img.pixels[left + 1]} ${img.pixels[left + 2]} ${img.pixels[left + 3]}")
      println("${img.pixels[right]} ${img.pixels[right + 1]} ${img.pixels[right + 2]} ${img.pixels[right + 3]}")
    },
    None => println("not decoded"),
  }
  let rubbish = "this is not a webp".encode_utf8()
  println("is webp ${is_webp(rubbish)}")
  match decode_webp(rubbish) {
    Some(_) => println("decoded rubbish"),
    None => println("rubbish refused"),
  }
}
`
	bin := compileCached(t, lookClang(t), emitWithPrelude(t, src), "-L"+webpDir, "-lwebp")
	raw, err := command(bin).Output()
	if err != nil {
		t.Fatalf("running the webp binary failed: %v", err)
	}
	got := strings.TrimSpace(string(raw))
	want := strings.Join([]string{
		"is webp true",
		"16 8 512",
		"255 0 0 255",
		"0 0 255 128",
		"is webp false",
		"rubbish refused",
	}, "\n")
	if got != want {
		t.Errorf("output:\n%s\nwant:\n%s", got, want)
	}
}
