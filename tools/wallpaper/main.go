// Command wallpaper draws Oberon's own wallpaper: a small reddish moon in front
// of a pale blue-green ice giant. Run it from the repository's root with
//
//	go run ./tools/wallpaper internal/style/wallpaper.jpg
package main

import (
	"image"
	"image/color"
	"image/jpeg"
	"log"
	"math"
	"math/rand/v2"
	"os"
)

const width, height = 2560, 1440

type vec [3]float64

func (a vec) add(b vec) vec       { return vec{a[0] + b[0], a[1] + b[1], a[2] + b[2]} }
func (a vec) mul(k float64) vec   { return vec{a[0] * k, a[1] * k, a[2] * k} }
func (a vec) dot(b vec) float64   { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }
func (a vec) unit() vec           { return a.mul(1 / math.Sqrt(a.dot(a))) }
func mix(a, b vec, t float64) vec { return a.mul(1 - t).add(b.mul(t)) }
func smooth(a, b, x float64) float64 {
	t := min(max((x-a)/(b-a), 0), 1)
	return t * t * (3 - 2*t)
}

var lattice [256][256]float64

// noise is smooth value noise, summed over a few octaves.
func noise(x, y float64) float64 {
	sum, amp := 0.0, 0.5
	for range 5 {
		xi, yi := math.Floor(x), math.Floor(y)
		fx, fy := x-xi, y-yi
		fx, fy = fx*fx*(3-2*fx), fy*fy*(3-2*fy)
		at := func(dx, dy int) float64 { return lattice[(int(yi)+dy)&255][(int(xi)+dx)&255] }
		sum += amp * ((at(0, 0)*(1-fx)+at(1, 0)*fx)*(1-fy) + (at(0, 1)*(1-fx)+at(1, 1)*fx)*fy)
		x, y, amp = x*2+17, y*2+31, amp/2
	}
	return sum
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: wallpaper OUT.jpg")
	}
	r := rand.New(rand.NewPCG(4, 1787)) // Oberon was found in 1787
	for y := range lattice {
		for x := range lattice[y] {
			lattice[y][x] = r.Float64()
		}
	}
	px := make([]vec, width*height)
	light := vec{-0.72, -0.5, 0.48}.unit()
	const gx, gy, gr = 2120.0, 1500.0, 1080.0 // the ice giant
	const mx, my, mr = 1010.0, 520.0, 118.0   // the moon
	for y := range height {
		for x := range width {
			fx, fy := float64(x), float64(y)
			// Space, with a faint haze.
			haze := noise(fx/620, fy/620)
			c := mix(vec{.012, .020, .040}, vec{.030, .075, .105}, smooth(.3, .8, haze))
			dx, dy := (fx-gx)/gr, (fy-gy)/gr
			d := math.Hypot(dx, dy)
			// The glow of its air.
			c = c.add(vec{.10, .30, .34}.mul(math.Exp(-max(d-1, 0)*7) * 0.55 * smooth(-1.1, .6, -(dx*.72+dy*.7))))
			if d < 1 {
				n := vec{dx, dy, math.Sqrt(1 - d*d)}
				lit := smooth(-.12, 1, n.dot(light))
				band := noise(3+dx*.7, 9+(dy*.94+dx*.34)*7)
				body := mix(vec{.18, .47, .54}, vec{.42, .74, .74}, smooth(.25, .75, band))
				rim := math.Pow(1-n[2], 3)
				disc := body.mul(.03 + .82*lit).add(vec{.25, .55, .58}.mul(rim * lit * .5))
				c = mix(c, disc, smooth(0, .0025, 1-d))
			}
			dx, dy = (fx-mx)/mr, (fy-my)/mr
			if d = math.Hypot(dx, dy); d < 1 {
				n := vec{dx, dy, math.Sqrt(1 - d*d)}
				lit := smooth(-.05, 1, n.dot(light))
				t := noise(40+dx*3.2, 60+dy*3.2)
				body := mix(vec{.42, .29, .24}, vec{.80, .62, .52}, smooth(.3, .7, t))
				c = mix(c, body.mul(.02+.95*lit), smooth(0, .016, 1-d))
			}
			px[y*width+x] = c
		}
	}
	// Stars, only where there is space.
	for range 900 {
		x, y := r.Float64()*width, r.Float64()*height
		if math.Hypot(x-gx, y-gy) < gr+30 || math.Hypot(x-mx, y-my) < mr+8 {
			continue
		}
		b := 0.12 + 0.75*math.Pow(r.Float64(), 5)
		size := 0.7 + 0.9*b
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				ix, iy := int(x)+dx, int(y)+dy
				if ix < 0 || iy < 0 || ix >= width || iy >= height {
					continue
				}
				d := math.Hypot(float64(ix)-x, float64(iy)-y) / size
				px[iy*width+ix] = px[iy*width+ix].add(vec{.85, .92, 1}.mul(b * math.Exp(-d*d)))
			}
		}
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for i, c := range px {
		// A little noise hides the steps in the dark gradients.
		grain := (r.Float64() - .5) * 1.6
		var b [3]uint8
		for k := range b {
			b[k] = uint8(min(max(c[k]*255+grain, 0), 255))
		}
		img.SetRGBA(i%width, i/width, color.RGBA{b[0], b[1], b[2], 255})
	}
	f, err := os.Create(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 86}); err != nil {
		log.Fatal(err)
	}
	if err := f.Close(); err != nil {
		log.Fatal(err)
	}
}
