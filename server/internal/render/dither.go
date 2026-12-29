package render

import (
	"image"

	"golang.org/x/image/draw"
)

// dither scales a greyscale picture to w x h and turns it into pure black
// and white dots, like a newspaper photo: the contrast is stretched, then
// the error is diffused after Atkinson, which passes on only 6/8 of it and so
// keeps highlights and shadows clean.
func dither(src *image.Gray, w, h int) *image.Gray {
	out := image.NewGray(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(out, out.Bounds(), src, src.Bounds(), draw.Src, nil)
	lo, hi := levels(out)
	v := make([]float64, w*h)
	for i, p := range out.Pix {
		v[i] = (float64(p) - lo) / (hi - lo)
	}
	for y := range h {
		for x := range w {
			i := y*w + x
			var q float64
			if v[i] >= 0.5 {
				q = 1
			}
			e := (v[i] - q) / 8
			out.Pix[i] = uint8(q * 255)
			for _, d := range [6][2]int{{1, 0}, {2, 0}, {-1, 1}, {0, 1}, {1, 1}, {0, 2}} {
				if nx, ny := x+d[0], y+d[1]; nx >= 0 && nx < w && ny < h {
					v[ny*w+nx] += e
				}
			}
		}
	}
	return out
}

// levels are the darkest and brightest greys that matter: 2 % at each end is
// cut off. Pictures with little contrast are stretched only so far, so an
// almost plain cover doesn't turn into noise.
func levels(g *image.Gray) (lo, hi float64) {
	var hist [256]int
	for _, p := range g.Pix {
		hist[p]++
	}
	cut := len(g.Pix) / 50
	l, h := 0, 255
	for n := hist[0]; n <= cut && l < 254; n += hist[l] {
		l++
	}
	for n := hist[255]; n <= cut && h > l+1; n += hist[h] {
		h--
	}
	lo, hi = float64(l), float64(h)
	if d := 96 - (hi - lo); d > 0 {
		lo, hi = lo-d*lo/255, hi+d*(1-lo/255)
	}
	return lo, hi
}
