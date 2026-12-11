package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

// Beckon's mark is a call: an amber dot with two arcs going out to the right.
// The app icon and the menu bar icons are drawn here, so no binary assets
// can drift from the design. Coordinates are fractions of the canvas; for
// the app icon the canvas is the whole tile.

const (
	dotX, dotY, dotR = 0.34, 0.50, 0.106
	arc1, arc2, arcW = 0.236, 0.386, 0.07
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

// writeAppIcon writes the app icon as an Icon Composer document, which
// actool compiles into the app. macOS 26 and later shrink a plain .icns onto
// a gray tile; from a .icon they draw the tile, glass and shadow themselves.
func writeAppIcon(dir string) error {
	const n = 1024
	dot := &canvas{n: n, px: make([][4]float64, n*n)}
	dot.paint(circle(dotX, dotY, dotR), solid(.95, .6, .29, 1))
	arcs := &canvas{n: n, px: make([][4]float64, n*n)}
	arcs.paint(arc(dotX, dotY, arc2, arcW, arcFrom, arcTo), solid(.95, .6, .29, .55))
	arcs.paint(arc(dotX, dotY, arc1, arcW, arcFrom, arcTo), solid(.95, .6, .29, .9))
	if err := os.MkdirAll(filepath.Join(dir, "Assets"), 0o755); err != nil {
		return err
	}
	for name, b := range map[string][]byte{
		"icon.json":       []byte(iconJSON),
		"Assets/dot.png":  dot.png(),
		"Assets/arcs.png": arcs.png(),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// iconJSON lays the mark over a warm ink tile, as Icon Composer would save it.
const iconJSON = `{
  "fill" : {
    "automatic-gradient" : "extended-srgb:0.17000,0.15000,0.13000,1.00000"
  },
  "groups" : [
    {
      "layers" : [
        { "image-name" : "dot.png", "name" : "dot" },
        { "image-name" : "arcs.png", "name" : "arcs" }
      ],
      "shadow" : { "kind" : "neutral", "opacity" : 0.5 },
      "translucency" : { "enabled" : false, "value" : 0.5 }
    }
  ],
  "supported-platforms" : { "squares" : "shared" }
}
`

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
