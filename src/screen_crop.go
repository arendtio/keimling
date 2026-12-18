package main

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"math"
)

// cropScreenJPEG crops a fractional region out of a JPEG frame and scales the
// result for readability. Small regions are enlarged up to four times, while
// larger regions are capped so one model image keeps its text legible without
// exploding the token cost.
func cropScreenJPEG(jpegBytes []byte, x, y, w, h float64) ([]byte, int, int, error) {
	if len(jpegBytes) == 0 {
		return nil, 0, 0, errors.New("no picture")
	}
	src, err := jpeg.Decode(bytes.NewReader(jpegBytes))
	if err != nil {
		return nil, 0, 0, err
	}
	bounds := src.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	if srcW < 1 || srcH < 1 {
		return nil, 0, 0, errors.New("empty picture")
	}
	fx, fy := clampFrac(x), clampFrac(y)
	fw, fh := clampFrac(w), clampFrac(h)
	x0 := int(math.Round(fx * float64(srcW)))
	y0 := int(math.Round(fy * float64(srcH)))
	cw := int(math.Round(fw * float64(srcW)))
	ch := int(math.Round(fh * float64(srcH)))
	if cw < 1 {
		cw = 1
	}
	if ch < 1 {
		ch = 1
	}
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x0 >= srcW {
		x0 = srcW - 1
	}
	if y0 >= srcH {
		y0 = srcH - 1
	}
	if x0+cw > srcW {
		cw = srcW - x0
	}
	if y0+ch > srcH {
		ch = srcH - y0
	}
	if cw < 1 || ch < 1 {
		return nil, 0, 0, errors.New("crop is outside the picture")
	}
	if fx <= 0 && fy <= 0 && cw == srcW && ch == srcH {
		return jpegBytes, srcW, srcH, nil
	}
	scale := 1600.0 / float64(maxInt(cw, ch))
	if scale > 4 {
		scale = 4
	}
	if scale <= 0 {
		scale = 1
	}
	tw := int(math.Round(float64(cw) * scale))
	th := int(math.Round(float64(ch) * scale))
	if tw < 1 {
		tw = 1
	}
	if th < 1 {
		th = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	minX, minY := bounds.Min.X, bounds.Min.Y
	for ty := 0; ty < th; ty++ {
		sy := y0 + int(float64(ty)*float64(ch)/float64(th))
		if sy >= y0+ch {
			sy = y0 + ch - 1
		}
		for tx := 0; tx < tw; tx++ {
			sx := x0 + int(float64(tx)*float64(cw)/float64(tw))
			if sx >= x0+cw {
				sx = x0 + cw - 1
			}
			dst.Set(tx, ty, src.At(minX+sx, minY+sy))
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: jpegQuality()}); err != nil {
		return nil, 0, 0, err
	}
	return out.Bytes(), tw, th, nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
