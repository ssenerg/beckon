package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

// Beckon's mark is a call: an amber dot with two arcs going out to the right.
// The app icon and the menu bar icons are drawn here, so no binary assets
// can drift from the design. Coordinates are fractions of the canvas.

const (
	dotX, dotY, dotR = 0.37, 0.50, 0.085
	arc1, arc2, arcW = 0.19, 0.31, 0.056
	arcFrom, arcTo   = -50.0, 50.0 // degrees, counter-clockwise from 3 o'clock
)

type canvas struct {
	n  int
	px [][4]float64 // premultiplied RGBA
}

// paint composites col over the canvas wherever in() holds, 4x4 supersampled.
func (c *canvas) paint(in func(x, y float64) bool, col func(x, y float64) [4]float64) {
	const ss = 4
	for py := range c.n {
		for px := range c.n {
			hit := 0
			for sy := range ss {
				for sx := range ss {
					if in((float64(px)+(float64(sx)+.5)/ss)/float64(c.n), (float64(py)+(float64(sy)+.5)/ss)/float64(c.n)) {
						hit++
					}
				}
			}
			if hit == 0 {
				continue
			}
			k := col((float64(px)+.5)/float64(c.n), (float64(py)+.5)/float64(c.n))
			a := k[3] * float64(hit) / ss / ss
			d := &c.px[py*c.n+px]
			for i := range 3 {
				d[i] = k[i]*a + d[i]*(1-a)
			}
			d[3] = a + d[3]*(1-a)
		}
	}
}

func (c *canvas) png() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, c.n, c.n))
	for i, p := range c.px {
		if p[3] == 0 {
			continue
		}
		img.SetNRGBA(i%c.n, i/c.n, color.NRGBA{u8(p[0] / p[3]), u8(p[1] / p[3]), u8(p[2] / p[3]), u8(p[3])})
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

func u8(v float64) uint8 { return uint8(math.Round(math.Max(0, math.Min(1, v)) * 255)) }

func solid(r, g, b, a float64) func(x, y float64) [4]float64 {
	return func(x, y float64) [4]float64 { return [4]float64{r, g, b, a} }
}

func circle(cx, cy, r float64) func(x, y float64) bool {
	return func(x, y float64) bool { return (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r }
}

// arc is a stroked arc around (cx, cy) with round caps.
func arc(cx, cy, r, w, from, to float64) func(x, y float64) bool {
	ends := [2]func(x, y float64) bool{}
	for i, deg := range [2]float64{from, to} {
		t := deg * math.Pi / 180
		ends[i] = circle(cx+r*math.Cos(t), cy-r*math.Sin(t), w/2)
	}
	return func(x, y float64) bool {
		d := math.Hypot(x-cx, y-cy)
		t := math.Atan2(cy-y, x-cx) * 180 / math.Pi
		return math.Abs(d-r) <= w/2 && t >= from && t <= to || ends[0](x, y) || ends[1](x, y)
	}
}

// squircleF is < 1 inside the macOS app-icon shape (824/1024 of the canvas).
func squircleF(x, y, dy float64) float64 {
	u, v := math.Abs(x-.5)/.402, math.Abs(y-.5-dy)/.402
	return math.Pow(u*u*u*u*u+v*v*v*v*v, .2)
}

func logoPNG(n int) []byte {
	c := &canvas{n: n, px: make([][4]float64, n*n)}
	body := func(x, y float64) bool { return squircleF(x, y, 0) < 1 }
	// soft drop shadow
	c.paint(func(x, y float64) bool { return squircleF(x, y, .012) < 1.08 }, func(x, y float64) [4]float64 {
		f := squircleF(x, y, .012)
		return [4]float64{0, 0, 0, .38 * (1 - smooth(.97, 1.08, f))}
	})
	// warm ink body, lit from the top
	c.paint(body, func(x, y float64) [4]float64 {
		t := smooth(.1, .9, y)
		return [4]float64{lerp(.20, .085, t), lerp(.176, .075, t), lerp(.157, .066, t), 1}
	})
	// the dot's light on the body
	c.paint(body, func(x, y float64) [4]float64 {
		d := math.Hypot(x-dotX, y-dotY) / .42
		return [4]float64{.95, .6, .29, .24 * math.Pow(math.Max(0, 1-d), 2)}
	})
	c.paint(arc(dotX, dotY, arc2, arcW, arcFrom, arcTo), solid(.95, .6, .29, .5))
	c.paint(arc(dotX, dotY, arc1, arcW, arcFrom, arcTo), solid(.95, .6, .29, .88))
	c.paint(circle(dotX, dotY, dotR), func(x, y float64) [4]float64 {
		t := smooth(-1, 1, (x-dotX+y-dotY)/dotR)
		return [4]float64{lerp(.99, .9, t), lerp(.75, .47, t), lerp(.46, .17, t), 1}
	})
	return c.png()
}

// trayPNG is the menu bar template icon: the mark, with faint arcs while nobody waits.
func trayPNG(calling bool) []byte {
	c := &canvas{n: 44, px: make([][4]float64, 44*44)}
	arcs := .3
	if calling {
		arcs = 1
	}
	c.paint(arc(.3, .5, .24, .095, -48, 48), solid(0, 0, 0, arcs))
	c.paint(arc(.3, .5, .42, .095, -48, 48), solid(0, 0, 0, arcs*.75))
	c.paint(circle(.3, .5, .1), solid(0, 0, 0, 1))
	return c.png()
}

// writeIconset renders the app icon at every size iconutil expects.
func writeIconset(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, s := range []int{16, 32, 128, 256, 512} {
		for _, scale := range []int{1, 2} {
			name := fmt.Sprintf("icon_%dx%d.png", s, s)
			if scale == 2 {
				name = fmt.Sprintf("icon_%dx%d@2x.png", s, s)
			}
			if err := os.WriteFile(filepath.Join(dir, name), logoPNG(s*scale), 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

func smooth(a, b, x float64) float64 {
	t := math.Max(0, math.Min(1, (x-a)/(b-a)))
	return t * t * (3 - 2*t)
}

func lerp(a, b, t float64) float64 { return a + (b-a)*t }
