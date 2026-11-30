package tui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func TestRenderTerminalImage(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 30), G: uint8(y * 30), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	out, err := renderTerminalImage(buf.Bytes(), 40)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "▀") || !strings.Contains(out, "\x1b[38;2;") {
		t.Fatalf("unexpected image output: %q", out)
	}
}
