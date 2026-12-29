package ha

import (
	"image"
	"image/color"
	"math"
)

// demoCover draws the invented cover of the nth demo track: a moon over
// water, a sun over hills, or rings.
func demoCover(n int) *image.Gray {
	const s = CoverSize
	g := image.NewGray(image.Rect(0, 0, s, s))
	for py := range s {
		for px := range s {
			x, y := float64(px)/s, float64(py)/s
			var v float64
			switch n % 3 {
			case 0:
				v = 0.1 + 0.35*y
				if math.Hypot(x-0.62, y-0.3) < 0.17 {
					v = 1
				} else if y > 0.62 {
					v = 0.12 + 0.25*(1-y)
					if math.Abs(x-0.62) < 0.2-0.3*(y-0.62) && math.Sin(y*130) > 0 {
						v = 0.9
					}
				}
			case 1:
				v = 1 - 0.4*y
				if math.Hypot(x-0.3, y-0.32) < 0.14 {
					v = 0.45
				}
				if y > 0.62+0.1*math.Sin(x*6) {
					v = 0.4
				}
				if y > 0.78+0.08*math.Sin(x*5+2) {
					v = 0.05
				}
			default:
				d := math.Hypot(x-0.5, y-0.5)
				v = 0.5 + 0.5*math.Cos(d*40)*(1-d)
			}
			g.SetGray(px, py, color.Gray{uint8(math.Round(255 * max(0, min(1, v))))})
		}
	}
	return g
}
