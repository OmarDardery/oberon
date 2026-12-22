package style

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
)

// rgb is an sRGB colour with channels from 0 to 1.
type rgb [3]float64

var hexPattern = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// ValidColor reports whether s is a colour as "#RRGGBB".
func ValidColor(s string) bool { return hexPattern.MatchString(s) }

// parseHex reads a colour that ValidColor accepts.
func parseHex(s string) rgb {
	n, _ := strconv.ParseUint(s[1:], 16, 32)
	return rgb{float64(n>>16) / 255, float64(n>>8&255) / 255, float64(n&255) / 255}
}

func (c rgb) hex() string {
	b := [3]int{}
	for i, v := range c {
		b[i] = int(math.Round(min(max(v, 0), 1) * 255))
	}
	return fmt.Sprintf("#%02X%02X%02X", b[0], b[1], b[2])
}

// over puts a layer of c with the given opacity on top of base, the way a
// browser does (in sRGB).
func (c rgb) over(base rgb, alpha float64) rgb {
	for i := range c {
		c[i] = c[i]*alpha + base[i]*(1-alpha)
	}
	return c
}

func toLinear(v float64) float64 {
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func fromLinear(v float64) float64 {
	if v <= 0.0031308 {
		return v * 12.92
	}
	return 1.055*math.Pow(v, 1/2.4) - 0.055
}

// luminance is WCAG's relative luminance.
func (c rgb) luminance() float64 {
	return 0.2126*toLinear(c[0]) + 0.7152*toLinear(c[1]) + 0.0722*toLinear(c[2])
}

// contrast is WCAG's contrast ratio, from 1 to 21.
func contrast(a, b rgb) float64 {
	la, lb := a.luminance(), b.luminance()
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

// oklab is a colour in OKLab, where equal steps look equally large.
type oklab struct{ l, a, b float64 }

func (c rgb) oklab() oklab {
	r, g, b := toLinear(c[0]), toLinear(c[1]), toLinear(c[2])
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	return oklab{
		0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s,
	}
}

func (c oklab) chroma() float64 { return math.Hypot(c.a, c.b) }

// hue is in radians, from 0 to 2π.
func (c oklab) hue() float64 {
	h := math.Atan2(c.b, c.a)
	if h < 0 {
		h += 2 * math.Pi
	}
	return h
}

// oklch makes a colour from lightness, chroma and hue. Chroma that a screen
// can't show at that lightness is lowered until it can.
func oklch(l, c, h float64) rgb {
	for {
		a, b := c*math.Cos(h), c*math.Sin(h)
		l1 := math.Pow(l+0.3963377774*a+0.2158037573*b, 3)
		m1 := math.Pow(l-0.1055613458*a-0.0638541728*b, 3)
		s1 := math.Pow(l-0.0894841775*a-1.2914855480*b, 3)
		lin := rgb{
			4.0767416621*l1 - 3.3077115913*m1 + 0.2309699292*s1,
			-1.2684380046*l1 + 2.6097574011*m1 - 0.3413193965*s1,
			-0.0041960863*l1 - 0.7034186147*m1 + 1.7076147010*s1,
		}
		ok := true
		for _, v := range lin {
			ok = ok && v > -0.0005 && v < 1.0005
		}
		if ok || c <= 0 {
			for i, v := range lin {
				lin[i] = fromLinear(min(max(v, 0), 1))
			}
			return lin
		}
		c -= 0.004
	}
}
