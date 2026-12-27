package assets

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"math"
	"sync"

	xdraw "golang.org/x/image/draw"
)

// Crop is a focus point for a rendition: X/Y are percentages (0..100) of the
// free margin in each axis, Zoom >= 1.0 shrinks the crop window (zooms in).
// This mirrors draft.Crop without importing the draft package.
type Crop struct {
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	Zoom float64 `json:"zoom"`
}

// RenditionUsage names the accepted /r/{hash}/{usage}.webp usages.
const (
	UsageLoading = "loading"
	UsagePick    = "pick"
	UsageBan     = "ban"
	UsageDialog  = "dialog"
)

// RenditionSize is the 2x pixel target for one usage.
type RenditionSize struct {
	W int `json:"w"`
	H int `json:"h"`
}

// RenditionMaxBytes is the file-size budget for every rendition.
const RenditionMaxBytes = 150 << 10

var (
	renditionMu     sync.RWMutex
	renditionSizes  = DefaultRenditionSizes()
	renditionQualLo = 85
	renditionQualHi = 90
)

// DefaultRenditionSizes is the default size table (2x the CSS slot size).
func DefaultRenditionSizes() map[string]RenditionSize {
	return map[string]RenditionSize{
		UsageLoading: {W: 344, H: 940}, // 172x470 hero zone
		UsagePick:    {W: 248, H: 480}, // 124x240 pick slot
		UsageBan:     {W: 280, H: 280}, // 140x140 ban slot
		UsageDialog:  {W: 480, H: 720}, // 240x360 dialog preview
	}
}

// RenditionSizes returns a copy of the current usage size table.
func RenditionSizes() map[string]RenditionSize {
	renditionMu.RLock()
	defer renditionMu.RUnlock()
	out := make(map[string]RenditionSize, len(renditionSizes))
	for k, v := range renditionSizes {
		out[k] = v
	}
	return out
}

// SetRenditionSizes replaces the admin-configurable size table. Unknown or
// non-positive entries are ignored.
func SetRenditionSizes(table map[string]RenditionSize) {
	cur := DefaultRenditionSizes()
	for k, v := range table {
		if _, ok := cur[k]; ok && v.W > 0 && v.H > 0 {
			cur[k] = v
		}
	}
	renditionMu.Lock()
	renditionSizes = cur
	renditionMu.Unlock()
}

// SetRenditionQuality overrides the quality ladder (used by tests).
func SetRenditionQuality(hi, lo int) {
	renditionMu.Lock()
	renditionQualHi, renditionQualLo = hi, lo
	renditionMu.Unlock()
}

// RenditionResult is one generated rendition.
type RenditionResult struct {
	Bytes   []byte
	Width   int
	Height  int
	LowRes  bool
	Usage   string
	Quality int
}

// RenditionHash is the content hash of stored bytes (strong ETag base).
func RenditionHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ComputeCropRect returns the source crop rectangle for a target aspect ratio
// and focus/zoom. The window always covers the target aspect (never smaller
// than fit-to-cover) and never extends beyond the image.
func ComputeCropRect(srcW, srcH, tgtW, tgtH int, c Crop) image.Rectangle {
	if srcW <= 0 || srcH <= 0 || tgtW <= 0 || tgtH <= 0 {
		return image.Rect(0, 0, maxInt(srcW, 1), maxInt(srcH, 1))
	}
	zoom := c.Zoom
	if !finFloat(zoom) || zoom < 1 {
		zoom = 1
	}
	if zoom > 8 {
		zoom = 8
	}
	tgtRatio := float64(tgtW) / float64(tgtH)
	srcRatio := float64(srcW) / float64(srcH)
	// Fit-to-cover window at zoom 1.
	var cw, ch float64
	if srcRatio > tgtRatio {
		ch = float64(srcH)
		cw = ch * tgtRatio
	} else {
		cw = float64(srcW)
		ch = cw / tgtRatio
	}
	cw /= zoom
	ch /= zoom
	if cw > float64(srcW) {
		cw = float64(srcW)
	}
	if ch > float64(srcH) {
		ch = float64(srcH)
	}
	xp := clampFloat(c.X, 0, 100) / 100
	yp := clampFloat(c.Y, 0, 100) / 100
	left := (float64(srcW) - cw) * xp
	top := (float64(srcH) - ch) * yp
	left = clampFloat(left, 0, float64(srcW)-cw)
	top = clampFloat(top, 0, float64(srcH)-ch)
	r := image.Rect(int(math.Round(left)), int(math.Round(top)), int(math.Round(left+cw)), int(math.Round(top+ch)))
	if r.Dx() < 1 {
		r.Max.X = r.Min.X + 1
	}
	if r.Dy() < 1 {
		r.Max.Y = r.Min.Y + 1
	}
	if r.Max.X > srcW {
		r.Max.X = srcW
	}
	if r.Max.Y > srcH {
		r.Max.Y = srcH
	}
	return r
}

// RenderRendition crops src with the per-usage crop, resizes with Catmull-Rom
// to the target size (never upscaling beyond 1x the CSS size / source) and
// encodes WebP at quality >= 85 within 150 KB.
func RenderRendition(src []byte, usage string, c Crop) (RenditionResult, error) {
	renditionMu.RLock()
	size, ok := renditionSizes[usage]
	qhi, qlo := renditionQualHi, renditionQualLo
	renditionMu.RUnlock()
	if !ok {
		return RenditionResult{}, fmt.Errorf("%w: unknown rendition usage %q", ErrUnsupported, usage)
	}
	img, _, err := decodeImage(bytes.NewReader(src))
	if err != nil {
		return RenditionResult{}, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	base := toRGBA(img)
	srcW, srcH := base.Bounds().Dx(), base.Bounds().Dy()
	rect := ComputeCropRect(srcW, srcH, size.W, size.H, c)
	cw, ch := rect.Dx(), rect.Dy()

	// Pick the output size: 2x target if the crop has enough pixels, else
	// the largest scale >= 1x CSS (half the 2x target) that fits the crop,
	// else the crop's own pixel size. Never upscale.
	outW, outH := size.W, size.H
	lowRes := false
	if cw < size.W || ch < size.H {
		lowRes = true
		halfW, halfH := size.W/2, size.H/2
		scale := math.Min(float64(cw)/float64(halfW), float64(ch)/float64(halfH))
		if scale >= 1 {
			outW = maxInt(1, int(math.Round(float64(halfW)*scale)))
			outH = maxInt(1, int(math.Round(float64(halfH)*scale)))
		} else {
			outW, outH = cw, ch
		}
	}
	if outW > cw {
		outW = cw
	}
	if outH > ch {
		outH = ch
	}
	dst := image.NewRGBA(image.Rect(0, 0, outW, outH))
	if outW == cw && outH == ch {
		// Exact crop, no resampling needed.
		xdraw.Draw(dst, dst.Bounds(), base, rect.Min, xdraw.Src)
	} else {
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), base, rect, xdraw.Src, nil)
	}
	alpha := hasAlpha(dst)
	enc := ActiveEncoder()
	if alpha {
		clearHiddenRGB(dst)
	}
	res, err := compressWithLadder(dst, alpha, enc, RenditionMaxBytes, qhi, qlo, 5)
	if err != nil {
		return RenditionResult{}, err
	}
	return RenditionResult{
		Bytes: res.Bytes, Width: res.Width, Height: res.Height,
		LowRes: lowRes || res.Width < size.W || res.Height < size.H,
		Usage:  usage, Quality: res.Quality,
	}, nil
}
