package style

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	_ "image/png" // decoder
	"math"
	"sync"
)

// ownWallpaper is Oberon's own picture: a moon passing an ice giant. It is
// drawn by a program of Oberon's own, so it carries no one else's licence.
//
//go:embed wallpaper.jpg
var ownWallpaper []byte

// ownPicture reads it once.
var ownPicture = sync.OnceValue(func() *picture {
	p, err := readPicture(ownWallpaper)
	if err != nil {
		panic(err) // embedded in the binary
	}
	return p
})

// Limits on a wallpaper file, so a broken or hostile one can't eat the memory.
const (
	MaxWallpaperBytes = 10 << 20
	// A 4K screen has 8 million pixels. A photo takes up to 8 bytes a
	// pixel while it is read.
	maxPixels = 25_000_000
)

// picture is a wallpaper with what was read from it.
type picture struct {
	data  []byte
	mime  string
	thumb []byte // a small JPEG
	hash  string
	cells []rgb // the picture averaged down to a small grid
}

// reading lets one picture at a time take up memory.
var reading sync.Mutex

// readPicture checks and measures a PNG or JPEG file.
func readPicture(data []byte) (*picture, error) {
	reading.Lock()
	defer reading.Unlock()
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if errors.Is(err, image.ErrFormat) {
		return nil, errors.New("the picture must be a JPEG or PNG file")
	}
	if err != nil {
		return nil, fmt.Errorf("can't read the picture: %w", err)
	}
	if cfg.Width < 16 || cfg.Height < 16 || cfg.Width > maxPixels/cfg.Height {
		return nil, fmt.Errorf("the picture is %d by %d pixels; use one between 16 by 16 and 25 megapixels", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("can't read the picture: %w", err)
	}
	small := shrink(flatten(img), 480)
	var thumb bytes.Buffer
	if err := jpeg.Encode(&thumb, small, &jpeg.Options{Quality: 80}); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	p := &picture{data: data, mime: "image/" + format, thumb: thumb.Bytes(), hash: hex.EncodeToString(sum[:6])}
	grid := shrink(small, 240)
	for i := 0; i < len(grid.Pix); i += 4 {
		p.cells = append(p.cells, rgb{float64(grid.Pix[i]) / 255, float64(grid.Pix[i+1]) / 255, float64(grid.Pix[i+2]) / 255})
	}
	return p, nil
}

// flatten copies a picture to RGBA, on black where it is transparent.
func flatten(img image.Image) *image.RGBA {
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), image.Black, image.Point{}, draw.Src)
	draw.Draw(out, out.Bounds(), img, b.Min, draw.Over)
	return out
}

// shrink averages a picture down to at most size pixels on its long side.
func shrink(src *image.RGBA, size int) *image.RGBA {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	long := max(w, h)
	if long <= size {
		return src
	}
	nw, nh := max(1, w*size/long), max(1, h*size/long)
	out := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := range nh {
		y0, y1 := y*h/nh, (y+1)*h/nh
		for x := range nw {
			x0, x1 := x*w/nw, (x+1)*w/nw
			var sum [3]int
			for sy := y0; sy < y1; sy++ {
				row := src.Pix[sy*src.Stride+x0*4 : sy*src.Stride+x1*4]
				for i := 0; i < len(row); i += 4 {
					sum[0] += int(row[i])
					sum[1] += int(row[i+1])
					sum[2] += int(row[i+2])
				}
			}
			n := (y1 - y0) * (x1 - x0)
			i := y*out.Stride + x*4
			out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = uint8(sum[0]/n), uint8(sum[1]/n), uint8(sum[2]/n), 255
		}
	}
	return out
}

// hueBins is how finely hues are counted.
const hueBins = 36

// palette derives a dark palette from the picture. Its most widespread hue
// tints the surfaces and its most colourful one becomes the accent. The
// lightness of every colour is fixed, so the contrast doesn't depend on the
// picture.
func (p *picture) palette() map[string]string {
	var area, vivid [hueBins]float64
	var chroma, total float64
	for _, c := range p.cells {
		lab := c.oklab()
		ch := lab.chroma()
		bin := int(lab.hue()/(2*math.Pi)*hueBins) % hueBins
		area[bin] += ch
		// Colours near black or white look grey whatever their chroma says.
		vivid[bin] += ch * ch * ch * max(0, 1-math.Abs(lab.l-0.65)/0.55)
		chroma += ch
		total++
	}
	base, accent := peak(area), peak(vivid)
	// A picture without colour gets greys and a pale accent.
	mean := chroma / total
	tint := min(mean*0.45, 0.032)
	strong := min(max(mean*2.2, 0.02), 0.115)
	if mean < 0.012 {
		tint, strong = 0.003, 0.004
	}
	return map[string]string{
		"background": oklch(0.19, tint, base).hex(),
		"surface":    oklch(0.26, tint*1.2, base).hex(),
		"raised":     oklch(0.32, tint*1.3, base).hex(),
		"line":       oklch(0.39, tint*1.4, base).hex(),
		"text":       oklch(0.95, tint*0.4, base).hex(),
		"muted":      oklch(0.77, tint*0.8, base).hex(),
		"accent":     oklch(0.82, strong, accent).hex(),
		"onAccent":   oklch(0.20, min(strong, 0.03), accent).hex(),
		"ring":       oklch(0.87, strong*0.8, accent).hex(),
		"error":      oklch(0.74, 0.14, 0.38).hex(),
	}
}

// peak finds the strongest hue, counting its neighbours with it.
func peak(bins [hueBins]float64) float64 {
	best, at := -1.0, 0
	for i := range bins {
		v := bins[i] + 0.6*(bins[(i+1)%hueBins]+bins[(i+hueBins-1)%hueBins])
		if v > best {
			best, at = v, i
		}
	}
	return (float64(at) + 0.5) / hueBins * 2 * math.Pi
}

// readable is the contrast that text keeps on the wallpaper (WCAG AA).
const readable = 4.5

// veil is how opaque a layer of the background colour must be over the
// picture for every text colour to stay readable anywhere on it.
func (p *picture) veil(background rgb, texts ...rgb) float64 {
	need := 0.0
	for _, c := range p.cells {
		for _, t := range texts {
			if contrast(t, background.over(c, need)) >= readable {
				continue
			}
			lo, hi := need, 1.0
			for range 10 {
				mid := (lo + hi) / 2
				if contrast(t, background.over(c, mid)) >= readable {
					hi = mid
				} else {
					lo = mid
				}
			}
			need = hi
		}
	}
	return need
}
