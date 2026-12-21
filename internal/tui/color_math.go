package tui

import (
	"math"

	"github.com/gdamore/tcell/v3"
)

func srgbToLinear(v uint8) float64 {
	c := float64(v) / 255.0
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func linearToSRGB(x float64) uint8 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 255
	}
	var c float64
	if x <= 0.0031308 {
		c = 12.92 * x
	} else {
		c = 1.055*math.Pow(x, 1.0/2.4) - 0.055
	}
	v := math.Round(c * 255.0)
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// relativeLuminance computes W3C WCAG 2.1 relative luminance in [0, 1].
func relativeLuminance(c tcell.Color) float64 {
	if !c.Valid() {
		return 0
	}
	r, g, b := c.RGB()
	return 0.2126*srgbToLinear(uint8(r)) + 0.7152*srgbToLinear(uint8(g)) + 0.0722*srgbToLinear(uint8(b))
}

// contrastRatio computes the exact W3C WCAG 2.1 contrast ratio in [1, 21].
func contrastRatio(a, b tcell.Color) float64 {
	la := relativeLuminance(a)
	lb := relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// colorIsLightWCAG reports whether c has higher contrast with black than white.
func colorIsLightWCAG(c tcell.Color) bool {
	if !c.Valid() {
		return false
	}
	return relativeLuminance(c) > 0.179
}

// rgbToOKLab converts sRGB [0..255] to Björn Ottosson's OKLab (L, a, b).
func rgbToOKLab(r, g, b uint8) (L, a, ob float64) {
	lr := srgbToLinear(r)
	lg := srgbToLinear(g)
	lb := srgbToLinear(b)

	l := 0.4122214708*lr + 0.5363325363*lg + 0.0514459929*lb
	m := 0.2119034982*lr + 0.6806995451*lg + 0.1073969566*lb
	s := 0.0883024619*lr + 0.2817188376*lg + 0.6299787005*lb

	l_ := math.Cbrt(l)
	m_ := math.Cbrt(m)
	s_ := math.Cbrt(s)

	L = 0.2104542553*l_ + 0.7936177850*m_ - 0.0040720468*s_
	a = 1.9779984951*l_ - 2.4285922050*m_ + 0.4505937099*s_
	ob = 0.0259040371*l_ + 0.7827717662*m_ - 0.8086757660*s_
	return L, a, ob
}

func oklabToLinearRGB(L, a, ob float64) (r, g, b float64) {
	l_ := L + 0.3963377774*a + 0.2158037573*ob
	m_ := L - 0.1055613458*a - 0.0638541728*ob
	s_ := L - 0.0894841775*a - 1.2914855480*ob

	l := l_ * l_ * l_
	m := m_ * m_ * m_
	s := s_ * s_ * s_

	r = +4.0767416621*l - 3.3077115913*m + 0.2309699292*s
	g = -1.2684380046*l + 2.6097574011*m - 0.3413193965*s
	b = -0.0041960863*l - 0.7034186147*m + 1.7076147010*s
	return r, g, b
}

func inSRGBGamut(r, g, b float64) bool {
	const eps = 1e-4
	return r >= -eps && r <= 1+eps && g >= -eps && g <= 1+eps && b >= -eps && b <= 1+eps
}

// oklabToRGB converts OKLab back to sRGB, smoothly scaling chroma into the sRGB
// gamut when out of bounds so hue angle and perceptual lightness stay faithful.
func oklabToRGB(L, a, ob float64) (uint8, uint8, uint8) {
	if L <= 0 {
		return 0, 0, 0
	}
	if L >= 1 {
		return 255, 255, 255
	}
	r, g, b := oklabToLinearRGB(L, a, ob)
	if !inSRGBGamut(r, g, b) {
		lo, hi := 0.0, 1.0
		for range 12 {
			mid := (lo + hi) * 0.5
			mr, mg, mb := oklabToLinearRGB(L, a*mid, ob*mid)
			if inSRGBGamut(mr, mg, mb) {
				lo = mid
			} else {
				hi = mid
			}
		}
		r, g, b = oklabToLinearRGB(L, a*lo, ob*lo)
	}
	return linearToSRGB(r), linearToSRGB(g), linearToSRGB(b)
}

func oklabColor(L, a, ob float64) tcell.Color {
	r, g, b := oklabToRGB(L, a, ob)
	return tcell.NewRGBColor(int32(r), int32(g), int32(b))
}

// mixOKLab blends a toward b by t in [0, 1] inside perceptual OKLab space.
func mixOKLab(a, b tcell.Color, t float64) tcell.Color {
	if !a.Valid() || !b.Valid() {
		return a
	}
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	ar, ag, ab := a.RGB()
	br, bg, bb := b.RGB()
	aL, aa, aB := rgbToOKLab(uint8(ar), uint8(ag), uint8(ab))
	bL, ba, bB := rgbToOKLab(uint8(br), uint8(bg), uint8(bb))
	L := aL*(1-t) + bL*t
	oa := aa*(1-t) + ba*t
	ob := aB*(1-t) + bB*t
	return oklabColor(L, oa, ob)
}

// ensureContrastOKLab adjusts fg's OKLab lightness (preserving hue) until
// contrastRatio(res, bg) >= minRatio. Returns fg unchanged if already compliant.
func ensureContrastOKLab(fg, bg tcell.Color, minRatio float64) tcell.Color {
	if !fg.Valid() || !bg.Valid() || !fg.IsRGB() || !bg.IsRGB() {
		return fg
	}
	if contrastRatio(fg, bg) >= minRatio {
		return fg
	}
	r, g, b := fg.RGB()
	L, a, ob := rgbToOKLab(uint8(r), uint8(g), uint8(b))
	bgLight := colorIsLightWCAG(bg)

	if bgLight {
		// Darken L toward 0
		darkest := oklabColor(0, 0, 0)
		if contrastRatio(darkest, bg) < minRatio {
			return darkest
		}
		lo, hi := 0.0, L
		best := darkest
		for range 16 {
			mid := (lo + hi) * 0.5
			cand := oklabColor(mid, a, ob)
			if contrastRatio(cand, bg) >= minRatio {
				best = cand
				lo = mid
			} else {
				hi = mid
			}
		}
		return best
	}

	// Lighten L toward 1
	lightest := oklabColor(1, 0, 0)
	if contrastRatio(lightest, bg) < minRatio {
		return lightest
	}
	lo, hi := L, 1.0
	best := lightest
	for range 16 {
		mid := (lo + hi) * 0.5
		cand := oklabColor(mid, a, ob)
		if contrastRatio(cand, bg) >= minRatio {
			best = cand
			hi = mid
		} else {
			lo = mid
		}
	}
	return best
}

// ensureContrastAgainstAll adjusts fg in OKLab so it clears minRatio against
// every valid RGB background in bgs.
func ensureContrastAgainstAll(fg tcell.Color, bgs []tcell.Color, minRatio float64) tcell.Color {
	cur := fg
	for range len(bgs) {
		worstIdx := -1
		worstCR := math.Inf(1)
		for i, bg := range bgs {
			if !bg.Valid() || !bg.IsRGB() {
				continue
			}
			cr := contrastRatio(cur, bg)
			if cr < worstCR {
				worstCR = cr
				worstIdx = i
			}
		}
		if worstIdx < 0 || worstCR >= minRatio {
			return cur
		}
		cur = ensureContrastOKLab(cur, bgs[worstIdx], minRatio)
	}
	return cur
}

// bestOnColor selects the highest-contrast foreground ink for a filled pill or
// badge background (e.g. AccentPill, WarningPill), guaranteeing >= 4.5:1 for
// every possible RGB background color.
func bestOnColor(bg tcell.Color) tcell.Color {
	if !bg.Valid() || !bg.IsRGB() {
		return tcell.ColorDefault
	}
	warmDark := tcell.NewRGBColor(0x14, 0x11, 0x0F)
	warmLight := tcell.NewRGBColor(0xFF, 0xFB, 0xF7)
	cd := contrastRatio(warmDark, bg)
	cl := contrastRatio(warmLight, bg)
	if cd >= cl {
		if cd >= 4.5 {
			return warmDark
		}
		pureDark := tcell.NewRGBColor(0x00, 0x00, 0x00)
		pureLight := tcell.NewRGBColor(0xFF, 0xFF, 0xFF)
		if contrastRatio(pureDark, bg) >= contrastRatio(pureLight, bg) {
			return pureDark
		}
		return pureLight
	}
	if cl >= 4.5 {
		return warmLight
	}
	pureDark := tcell.NewRGBColor(0x00, 0x00, 0x00)
	pureLight := tcell.NewRGBColor(0xFF, 0xFF, 0xFF)
	if contrastRatio(pureLight, bg) >= contrastRatio(pureDark, bg) {
		return pureLight
	}
	return pureDark
}

// ensureSelectionBG derives a visibly tinted selection background that keeps
// primary FG readable at >= 4.5:1 WCAG AA contrast.
func ensureSelectionBG(bg, accent, fg tcell.Color, isLight bool) tcell.Color {
	target := 0.22
	if isLight {
		target = 0.16
	}
	sel := mixOKLab(bg, accent, target)
	if contrastRatio(fg, sel) >= 4.5 {
		return sel
	}
	// Binary search highest accent tint weight that preserves >= 4.5:1 FG contrast.
	lo, hi := 0.05, target
	best := mixOKLab(bg, accent, lo)
	if contrastRatio(fg, best) >= 4.5 {
		for range 12 {
			mid := (lo + hi) * 0.5
			cand := mixOKLab(bg, accent, mid)
			if contrastRatio(fg, cand) >= 4.5 {
				best = cand
				lo = mid
			} else {
				hi = mid
			}
		}
		return best
	}
	// If FG/BG is tight, nudge selection lightness away from FG while keeping accent hue.
	r, g, b := sel.RGB()
	L, a, ob := rgbToOKLab(uint8(r), uint8(g), uint8(b))
	if isLight {
		loL, hiL := L, 1.0
		best = oklabColor(1.0, a*0.35, ob*0.35)
		for range 14 {
			mid := (loL + hiL) * 0.5
			cand := oklabColor(mid, a*0.6, ob*0.6)
			if contrastRatio(fg, cand) >= 4.5 {
				best = cand
				hiL = mid
			} else {
				loL = mid
			}
		}
		return best
	}
	loL, hiL := 0.0, L
	best = oklabColor(0.0, a*0.35, ob*0.35)
	for range 14 {
		mid := (loL + hiL) * 0.5
		cand := oklabColor(mid, a*0.6, ob*0.6)
		if contrastRatio(fg, cand) >= 4.5 {
			best = cand
			loL = mid
		} else {
			hiL = mid
		}
	}
	return best
}
