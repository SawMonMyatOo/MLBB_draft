package assets

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"math"
)

// Image classification labels used by the hero portrait pipeline.
const (
	ClassCircleIcon  = "circle-icon"
	ClassSquareIcon  = "square-icon"
	ClassPortraitArt = "portrait-art"
)

// ClassifyImage decodes src and classifies it as circle-icon, square-icon or
// portrait-art. It is pure Go and deterministic.
func ClassifyImage(src []byte) (string, error) {
	img, _, err := decodeImage(bytes.NewReader(src))
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	return ClassifyDecoded(img), nil
}

// ClassifyImageBytes is an alias kept for callers that prefer the explicit
// name; classifyImage is the package-internal shorthand used by tests.
func ClassifyImageBytes(src []byte) (string, error) { return ClassifyImage(src) }

func classifyImage(src []byte) (string, error) { return ClassifyImage(src) }

// ClassifyDecoded classifies an already decoded image.
func ClassifyDecoded(img image.Image) string {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return ClassSquareIcon
	}
	long, short := w, h
	if h > w {
		long, short = h, w
	}
	nearSquare := float64(long-short) <= math.Max(2, 0.08*float64(long))
	// Square/circle icons are small; a large square image is still accepted as
	// portrait art when a cutout makes it art-like.
	if nearSquare && long <= 320 {
		cutout, uniform := cutoutProfile(img)
		ratio := opaqueRatio(img)
		if cutout && uniform && ratio >= 0.68 && ratio <= 0.84 {
			return ClassCircleIcon
		}
		return ClassSquareIcon
	}
	// Portrait art: short side >= 400 px, non-square with long side >= 600,
	// or a tall portrait canvas of at least 200×320 such as the Fandom wiki's
	// canonical 240×390 HeroNNN-portrait.png files.
	tallPortrait := h > w && short >= 200 && long >= 320 && float64(long)/float64(short) >= 1.2
	if short >= 400 || (!nearSquare && long >= 600) || tallPortrait {
		return ClassPortraitArt
	}
	if nearSquare {
		return ClassSquareIcon
	}
	return ClassSquareIcon
}

// cutoutProfile reports whether the corners are transparent or uniform and
// the midpoint of each edge is filled (non-background).
func cutoutProfile(img image.Image) (cutout bool, uniform bool) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 8 || h < 8 {
		return false, false
	}
	sampleBox := func(x0, y0, x1, y1 int) (r, g, bl, a, spread float64) {
		var n float64
		var rr, gg, bb, aa float64
		minR, minG, minB, maxR, maxG, maxB := 255.0, 255.0, 255.0, 0.0, 0.0, 0.0
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
				rr += float64(c.R)
				gg += float64(c.G)
				bb += float64(c.B)
				aa += float64(c.A)
				n++
				if float64(c.R) < minR {
					minR = float64(c.R)
				}
				if float64(c.R) > maxR {
					maxR = float64(c.R)
				}
				if float64(c.G) < minG {
					minG = float64(c.G)
				}
				if float64(c.G) > maxG {
					maxG = float64(c.G)
				}
				if float64(c.B) < minB {
					minB = float64(c.B)
				}
				if float64(c.B) > maxB {
					maxB = float64(c.B)
				}
			}
		}
		if n == 0 {
			return
		}
		spread = math.Max(maxR-minR, math.Max(maxG-minG, maxB-minB))
		return rr / n, gg / n, bb / n, aa / n, spread
	}
	cs := w / 10
	if cs < 2 {
		cs = 2
	}
	if cs > 8 {
		cs = 8
	}
	type corner struct{ r, g, bl, a, spread float64 }
	corners := []corner{}
	for _, xy := range [][2]int{{0, 0}, {w - cs, 0}, {0, h - cs}, {w - cs, h - cs}} {
		r, g, bl, a, sp := sampleBox(xy[0], xy[1], xy[0]+cs, xy[1]+cs)
		corners = append(corners, corner{r, g, bl, a, sp})
	}
	transparentCorners, uniformCorners := 0, 0
	var ref corner
	for i, c := range corners {
		if c.a <= 40 {
			transparentCorners++
		}
		if c.spread <= 24 {
			uniformCorners++
		}
		if i == 0 {
			ref = c
		}
	}
	cutout = transparentCorners >= 3
	uniform = uniformCorners >= 3
	if !cutout && uniform {
		// Uniform opaque corners of the same background colour: a flat icon
		// canvas with rounded/circular subject still counts as a cutout when
		// the edge midpoints differ from the corner colour.
		same := true
		for _, c := range corners[1:] {
			if math.Abs(c.r-ref.r)+math.Abs(c.g-ref.g)+math.Abs(c.bl-ref.bl) > 40 {
				same = false
				break
			}
		}
		if same {
			// Check edge midpoints against the corner colour.
			ms := cs
			if ms < 3 {
				ms = 3
			}
			mids := [][2]int{
				{w/2 - ms/2, 0}, {w/2 - ms/2, h - ms},
				{0, h/2 - ms/2}, {w - ms, h/2 - ms/2},
			}
			filled := 0
			for _, p := range mids {
				r, g, bl, a, _ := sampleBox(p[0], p[1], p[0]+ms, p[1]+ms)
				if a > 180 && math.Abs(r-ref.r)+math.Abs(g-ref.g)+math.Abs(bl-ref.bl) > 60 {
					filled++
				}
			}
			if filled >= 3 {
				cutout = true
			}
		}
	}
	// Edge midpoints must be filled (opaque or visibly different from corner).
	ms := cs
	if ms < 3 {
		ms = 3
	}
	midFilled := 0
	for _, p := range [][2]int{
		{w/2 - ms/2, 0}, {w/2 - ms/2, h - ms},
		{0, h/2 - ms/2}, {w - ms, h/2 - ms/2},
	} {
		r, g, bl, a, _ := sampleBox(p[0], p[1], p[0]+ms, p[1]+ms)
		if a > 180 && (math.Abs(r-ref.r)+math.Abs(g-ref.g)+math.Abs(bl-ref.bl) > 40 || !cutout) {
			midFilled++
		}
	}
	if cutout && midFilled < 3 {
		cutout = false
	}
	return cutout, uniform
}

func opaqueRatio(img image.Image) float64 {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return 0
	}
	// Sample a grid for speed on large images.
	step := 1
	if w*h > 400*400 {
		step = int(math.Sqrt(float64(w*h) / (400.0 * 400.0)))
		if step < 1 {
			step = 1
		}
	}
	opaque, total := 0, 0
	for y := 0; y < h; y += step {
		for x := 0; x < w; x += step {
			_, _, _, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			if a >= 0x8000 {
				opaque++
			}
			total++
		}
	}
	if total == 0 {
		return 0
	}
	return float64(opaque) / float64(total)
}

// AcceptsPortraitSlot reports whether a classified image may fill the hero
// portrait slot (only full portrait art is accepted).
func AcceptsPortraitSlot(class string) bool { return class == ClassPortraitArt }
