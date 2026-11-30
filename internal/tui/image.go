package tui

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// renderTerminalImage renders an image as truecolor half-blocks. This works in
// most modern terminals without a special graphics protocol.
func renderTerminalImage(data []byte, maxWidth int) (string, error) {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	b := src.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return "", fmt.Errorf("empty image")
	}
	if maxWidth < 10 {
		maxWidth = 10
	}
	const maxRows = 14
	width := min(maxWidth, 44)
	height := int(float64(width) * float64(b.Dy()) / float64(b.Dx()))
	if height < 2 {
		height = 2
	}
	if height > maxRows*2 {
		height = maxRows * 2
		width = int(float64(height) * float64(b.Dx()) / float64(b.Dy()))
		if width < 10 {
			width = 10
		}
	}
	if height%2 != 0 {
		height++
	}
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)

	var out strings.Builder
	for y := 0; y < height; y += 2 {
		for x := 0; x < width; x++ {
			top := blendOnDark(dst.At(x, y))
			bottom := top
			if y+1 < height {
				bottom = blendOnDark(dst.At(x, y+1))
			}
			fmt.Fprintf(&out, "\x1b[38;2;%d;%d;%dm\x1b[48;2;%d;%d;%dm▀",
				top.R, top.G, top.B, bottom.R, bottom.G, bottom.B)
		}
		out.WriteString("\x1b[0m\n")
	}
	return out.String(), nil
}

func blendOnDark(c color.Color) color.RGBA {
	r, g, b, a := c.RGBA()
	if a == 0 {
		return color.RGBA{}
	}
	f := float64(a) / 65535
	return color.RGBA{
		R: uint8(float64(r) / 257 * f),
		G: uint8(float64(g) / 257 * f),
		B: uint8(float64(b) / 257 * f),
		A: 255,
	}
}
