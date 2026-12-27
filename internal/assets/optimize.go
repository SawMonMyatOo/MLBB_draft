package assets

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Kind selects the per-type output limits. Every image that enters the app
// (upload, URL download or hero sync) goes through the same optimizer.
type Kind string

const (
	KindHeroAvatar   Kind = "hero-avatar"   // 256x256, <= 25 KB
	KindHeroPortrait Kind = "hero-portrait" // <= 1280 px long side, <= 220 KB, WebP q85-90 (floor 75)
	KindTeamLogo     Kind = "team-logo"     // 512 px long side, <= 40 KB, alpha kept
	KindPlayerPhoto  Kind = "player-photo"  // 540x960, <= 130 KB, alpha kept
	KindPlayerHead   Kind = "player-head"   // 256x256 head crop, <= 20 KB, WebP
	KindSpellIcon    Kind = "spell-icon"    // 128x128, <= 12 KB

	// Broadcast-frame media kinds (Media Library).
	KindBrandLogo   Kind = "brand-logo"   // <= 1024 long side, alpha kept, lossless WebP if <= 1.5x lossy else lossy >= 90
	KindFrameArt    Kind = "frame-art"    // 1920x1080 full frame PNG: lossless WebP <= 500 KB, else PNG-8
	KindCasterPhoto Kind = "caster-photo" // <= 512 px, <= 80 KB, alpha kept
	KindSponsorLogo Kind = "sponsor-logo" // <= 512 px, <= 60 KB, alpha kept
	// KindIcon is for role/lane icons (uploaded or imported): 128x128 max,
	// WebP with alpha, <= 12 KB.
	KindIcon Kind = "icon"
)

// Limit is one row of the output table.
type Limit struct {
	// MaxW and MaxH cap the long side (0 means "derived from the other"),
	// while WidthOnly means only the width is capped and the height follows
	// the aspect ratio.
	MaxW, MaxH int
	WidthOnly  bool
	// KeepAlpha forces an alpha-capable encoder path even when the pixels
	// are opaque.
	KeepAlpha bool
	// TargetBytes is the file-size budget.
	TargetBytes int
	// AlphaTargetBytes, when > 0, is the larger budget for cutout images
	// that keep transparency (e.g. hero portrait art with alpha).
	AlphaTargetBytes int
}

// Limits is the published size table.
var Limits = map[Kind]Limit{
	KindHeroAvatar:   {MaxW: 256, MaxH: 256, TargetBytes: 25 << 10},
	KindHeroPortrait: {MaxW: 1280, MaxH: 1280, TargetBytes: 220 << 10, AlphaTargetBytes: 220 << 10},
	KindTeamLogo:     {MaxW: 512, MaxH: 512, KeepAlpha: true, TargetBytes: 40 << 10},
	KindPlayerPhoto:  {MaxW: 540, MaxH: 960, KeepAlpha: true, TargetBytes: 130 << 10},
	KindPlayerHead:   {MaxW: 256, MaxH: 256, TargetBytes: 20 << 10},
	KindSpellIcon:    {MaxW: 128, MaxH: 128, TargetBytes: 12 << 10},

	KindBrandLogo:   {MaxW: 1024, MaxH: 1024, KeepAlpha: true, TargetBytes: 150 << 10},
	KindFrameArt:    {MaxW: 1920, MaxH: 1080, KeepAlpha: true, TargetBytes: 500 << 10},
	KindCasterPhoto: {MaxW: 512, MaxH: 512, KeepAlpha: true, TargetBytes: 80 << 10},
	KindSponsorLogo: {MaxW: 512, MaxH: 512, KeepAlpha: true, TargetBytes: 60 << 10},
	KindIcon:        {MaxW: 128, MaxH: 128, KeepAlpha: true, TargetBytes: 12 << 10},
}

// Quality ladder: start at 80, step down by 5 to a floor of 60, then shrink
// the dimensions by 10% and start again.
const (
	qualityStart = 80
	qualityFloor = 60
	qualityStep  = 5
	shrinkStep   = 0.9
	maxRounds    = 16
)

// ErrEncoder is returned when no encoder could produce output.
var ErrEncoder = errors.New("could not encode image")

// Result describes one optimized image.
type Result struct {
	Bytes       []byte
	Ext         string // ".webp", ".jpg" or ".png"
	MIME        string
	Width       int
	Height      int
	Quality     int
	Encoder     string // "cwebp" or "go-fallback"
	SourceBytes int
}

func (r Result) Size() int { return len(r.Bytes) }

// Optimize decodes an image, applies EXIF orientation, strips metadata,
// resizes (never upscaling) and encodes it to fit the Kind's budget using the
// active encoder strategy.
func Optimize(src []byte, kind Kind) (Result, error) {
	lim, ok := Limits[kind]
	if !ok {
		return Result{}, fmt.Errorf("%w: unknown kind %q", ErrUnsupported, kind)
	}
	img, format, err := decodeImage(bytes.NewReader(src))
	if err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	switch format {
	case "png", "jpeg", "gif", "webp":
	default:
		return Result{}, fmt.Errorf("%w: %s", ErrUnsupported, format)
	}
	base := toRGBA(img)
	if hasAlpha(base) {
		// Keep transparent pixels' colour but drop hidden RGB noise so the
		// encoders produce smaller files.
		clearHiddenRGB(base)
	}
	res := encodeImage(base, kind, lim, ActiveEncoder())
	res.SourceBytes = len(src)
	return res, nil
}

// OptimizePlayerHead crops a photo around the desired head focus (fx/fy in
// 0..1) and produces an exact 256x256 WebP within the 20 KB budget.
func OptimizePlayerHead(src []byte, fx, fy float64) (Result, error) {
	img, format, err := decodeImage(bytes.NewReader(src))
	if err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	switch format {
	case "png", "jpeg", "gif", "webp":
	default:
		return Result{}, fmt.Errorf("%w: %s", ErrUnsupported, format)
	}
	base := toRGBA(img)
	if hasAlpha(base) {
		clearHiddenRGB(base)
	}
	head := resizeExact(cropHead(base, fx, fy), 256, 256)
	res := encodePlayerHead(head, Limits[KindPlayerHead], ActiveEncoder())
	if res.Ext != ".webp" || len(res.Bytes) == 0 {
		return Result{}, fmt.Errorf("%w: player head needs a WebP encoder (cwebp or Python Pillow)", ErrEncoder)
	}
	if len(res.Bytes) > Limits[KindPlayerHead].TargetBytes {
		return Result{}, fmt.Errorf("%w: player head exceeds the 20 KB budget", ErrTooLarge)
	}
	res.SourceBytes = len(src)
	return res, nil
}

func cropHead(img *image.RGBA, fx, fy float64) *image.RGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return img
	}
	if !finFloat(fx) {
		fx = 0.5
	}
	if !finFloat(fy) {
		fy = 0.25
	}
	fx = clampFloat(fx, 0, 1)
	fy = clampFloat(fy, 0, 1)
	side := minInt(w, h)
	x0 := int(clampFloat(fx*float64(w)-float64(side)/2, 0, float64(w-side)))
	y0 := int(clampFloat(fy*float64(h)-float64(side)/2, 0, float64(h-side)))
	if side == w && side == h {
		return img
	}
	dst := image.NewRGBA(image.Rect(0, 0, side, side))
	srcRect := image.Rect(b.Min.X+x0, b.Min.Y+y0, b.Min.X+x0+side, b.Min.Y+y0+side)
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, srcRect, xdraw.Src, nil)
	return dst
}

func resizeExact(img *image.RGBA, w, h int) *image.RGBA {
	if img.Bounds().Dx() == w && img.Bounds().Dy() == h {
		return img
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), xdraw.Src, nil)
	return dst
}

func finFloat(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// encodeImage is the deterministic core shared by Optimize and the
// "already optimized?" check.
func encodeImage(base *image.RGBA, kind Kind, lim Limit, enc *encoder) Result {
	switch kind {
	case KindPlayerHead:
		return encodePlayerHead(resizeExact(cropHead(base, 0.5, 0.25), 256, 256), lim, enc)
	case KindBrandLogo:
		return encodeBrandLogo(resizeToLimit(base, lim), lim, enc)
	case KindFrameArt:
		return encodeFrameArt(resizeToLimit(base, lim), lim, enc)
	case KindHeroPortrait:
		resized := resizeToLimit(base, lim)
		// Hero portraits use their own high-quality ladder: start at 90,
		// step down by 5 to a floor of 75 (never below) before shrinking.
		if !isOpaque(resized) {
			target := lim.AlphaTargetBytes
			if target <= 0 {
				target = lim.TargetBytes
			}
			res, err := compressWithLadder(resized, true, enc, target, 90, 75, 5)
			if err != nil {
				return Result{}
			}
			return res
		}
		res, err := compressWithLadder(resized, false, enc, lim.TargetBytes, 90, 75, 5)
		if err != nil {
			return Result{}
		}
		return res
	}
	resized := resizeToLimit(base, lim)
	alpha := lim.KeepAlpha || !isOpaque(resized)
	res, err := compress(resized, alpha, enc, lim.TargetBytes)
	if err != nil {
		return Result{}
	}
	return res
}

// encodePlayerHead always keeps the exact 256x256 head crop and walks the
// WebP quality ladder until the 20 KB budget is met. No downscaling: a 256x256
// head must stay 256x256 for crisp OBS overlay cutouts.
func encodePlayerHead(img *image.RGBA, lim Limit, enc *encoder) Result {
	target := enc
	if enc.webp != nil {
		cp := *enc
		cp.encode = enc.webp
		cp.name = enc.webpName
		target = &cp
	}
	alpha := lim.KeepAlpha || !isOpaque(img)
	var best Result
	for q := 82; q >= 6; q -= 6 {
		out, err := target.encode(img, alpha, q)
		if err != nil {
			return Result{}
		}
		res := Result{
			Bytes: out.data, Ext: out.ext, MIME: out.mime,
			Width: img.Bounds().Dx(), Height: img.Bounds().Dy(),
			Quality: q, Encoder: target.name,
		}
		if best.Bytes == nil || len(res.Bytes) < len(best.Bytes) {
			best = res
		}
		if len(res.Bytes) <= lim.TargetBytes {
			return res
		}
	}
	return best
}

// encodeBrandLogo keeps alpha and picks lossless WebP when it is within 1.5x
// of the high-quality lossy encoding; otherwise it uses lossy at quality >= 90.
// The dimensions shrink 10% per round only when the budget is still exceeded.
func encodeBrandLogo(img *image.RGBA, lim Limit, enc *encoder) Result {
	cur := img
	scale := 1.0
	var best Result
	have := false
	for round := 0; round < 8; round++ {
		lossy, err := encodeLossyHQ(cur, enc, 92)
		if err != nil {
			return Result{}
		}
		cand := lossy
		if ll, ok := encodeLossless(cur, enc); ok && len(ll.data) <= (len(lossy.data)*3)/2 {
			cand = ll
		}
		if !have || len(cand.data) < len(best.Bytes) {
			best = Result{
				Bytes: cand.data, Ext: cand.ext, MIME: cand.mime,
				Width: cur.Bounds().Dx(), Height: cur.Bounds().Dy(), Quality: cand.quality, Encoder: enc.name,
			}
			have = true
		}
		if len(best.Bytes) <= lim.TargetBytes || cur.Bounds().Dx() <= 32 || cur.Bounds().Dy() <= 32 {
			break
		}
		scale *= shrinkStep
		cur = scaleImage(img, scale)
	}
	return best
}

// encodeFrameArt produces full-frame art: lossless WebP when libwebp is
// available and the result fits 500 KB, otherwise PNG-8 quantization (the
// sharp fallback for gradients and edges when no lossless WebP fits).
func encodeFrameArt(img *image.RGBA, lim Limit, enc *encoder) Result {
	if enc.lossless != nil {
		if ll, ok := encodeLossless(img, enc); ok && len(ll.data) <= lim.TargetBytes && ll.ext == ".webp" {
			return Result{Bytes: ll.data, Ext: ll.ext, MIME: ll.mime, Width: img.Bounds().Dx(), Height: img.Bounds().Dy(), Quality: 100, Encoder: enc.name}
		}
	}
	// PNG-8 ladder: 256, 128, 64, 32, 16 colours; keep the smallest attempt.
	sizes := []int{256, 128, 64, 32, 16}
	var best Result
	for _, colors := range sizes {
		pal := quantize(img, colors)
		var buf bytes.Buffer
		penc := png.Encoder{CompressionLevel: png.BestCompression}
		if err := penc.Encode(&buf, pal); err != nil {
			return Result{}
		}
		r := Result{
			Bytes: buf.Bytes(), Ext: ".png", MIME: "image/png",
			Width: img.Bounds().Dx(), Height: img.Bounds().Dy(), Quality: 0, Encoder: enc.name,
		}
		if best.Bytes == nil || len(r.Bytes) < len(best.Bytes) {
			best = r
		}
		if len(r.Bytes) <= lim.TargetBytes {
			return r
		}
	}
	return best
}

func encodeLossyHQ(img *image.RGBA, enc *encoder, quality int) (encodedResult, error) {
	out, err := enc.encode(img, true, quality)
	if err != nil {
		return encodedResult{}, err
	}
	return encodedResult{data: out.data, ext: out.ext, mime: out.mime, quality: quality}, nil
}

// encodeLossless returns a lossless encoding: lossless WebP when the encoder
// supports it, otherwise full-colour (RGBA, never quantized) PNG.
func encodeLossless(img *image.RGBA, enc *encoder) (encodedResult, bool) {
	if enc.lossless != nil {
		out, err := enc.lossless(img)
		if err == nil {
			return encodedResult{data: out.data, ext: out.ext, mime: out.mime, quality: 100}, true
		}
	}
	var buf bytes.Buffer
	penc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := penc.Encode(&buf, img); err != nil {
		return encodedResult{}, false
	}
	return encodedResult{data: buf.Bytes(), ext: ".png", mime: "image/png", quality: 100}, true
}

type encodedResult struct {
	data    []byte
	ext     string
	mime    string
	quality int
}

// compress runs the size ladder: quality 80, then 75…60, then shrink the
// dimensions by 10% and start over.
func compress(img *image.RGBA, alpha bool, enc *encoder, target int) (Result, error) {
	return compressWithLadder(img, alpha, enc, target, qualityStart, qualityFloor, qualityStep)
}

// compressWithLadder is compress with an explicit quality ladder.
func compressWithLadder(img *image.RGBA, alpha bool, enc *encoder, target, startQuality, floorQuality, step int) (Result, error) {
	quality := startQuality
	dimScale := 1.0
	var last Result
	haveLast := false
	for round := 0; round < maxRounds; round++ {
		cur := img
		if dimScale < 1 {
			cur = scaleImage(img, dimScale)
		}
		out, err := enc.encode(cur, alpha, quality)
		if err != nil {
			return Result{}, fmt.Errorf("%w: %v", ErrEncoder, err)
		}
		dinfo := Result{
			Bytes:   out.data,
			Ext:     out.ext,
			MIME:    out.mime,
			Width:   cur.Bounds().Dx(),
			Height:  cur.Bounds().Dy(),
			Quality: quality,
			Encoder: enc.name,
		}
		if !haveLast || len(out.data) < len(last.Bytes) {
			last = dinfo
		}
		haveLast = true
		if len(out.data) <= target {
			return dinfo, nil
		}
		// Adaptive step: lower the quality by 5 down to the 60 floor, then
		// shrink the dimensions by 10% and start over. The last attempt is
		// kept so a very noisy image still returns its smallest encoding.
		if quality-step >= floorQuality {
			quality -= step
			continue
		}
		quality = startQuality
		dimScale *= shrinkStep
		// The ladder ends when the image is too small to shrink further.
		if cur.Bounds().Dx() <= 24 || cur.Bounds().Dy() <= 24 {
			break
		}
	}
	// The smallest attempt is still over budget. Return it rather than fail
	// the upload; callers log the overshoot.
	if haveLast {
		return last, nil
	}
	return Result{}, ErrEncoder
}

// ActiveEncoderPresetName reports the production encoder strategy by looking
// at the installed tools, without pinning the cached choice (fallback tests).
func ActiveEncoderPresetName() string {
	if p := findCWebP(); p != "" && probeCWebP(p) {
		return "cwebp"
	}
	return "go-fallback"
}

// IsOptimizedResult decodes head and reports whether re-running the pipeline
// on it would produce the same bytes, i.e. the file is already in the
// optimizer's final form.
func IsOptimizedResult(head []byte, kind Kind) bool {
	lim, ok := Limits[kind]
	if !ok {
		return false
	}
	img, _, err := decodeImage(bytes.NewReader(head))
	if err != nil {
		return false
	}
	base := toRGBA(img)
	res := encodeImage(base, kind, lim, ActiveEncoder())
	if res.Bytes == nil {
		return false
	}
	return bytes.Equal(res.Bytes, head)
}

func toRGBA(img image.Image) *image.RGBA {
	b := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, xdraw.Over, nil)
	return dst
}

func hasAlpha(img *image.RGBA) bool { return !isOpaque(img) }

func clearHiddenRGB(img *image.RGBA) {
	p := img.Pix
	for i := 3; i < len(p); i += 4 {
		if p[i] == 0 {
			p[i-3], p[i-2], p[i-1] = 0, 0, 0
		}
	}
}

// resizeToLimit scales down to fit the limit, preserving the aspect ratio.
func resizeToLimit(img *image.RGBA, lim Limit) *image.RGBA {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return img
	}
	scale := 1.0
	if lim.WidthOnly {
		if lim.MaxW > 0 && w > lim.MaxW {
			scale = float64(lim.MaxW) / float64(w)
		}
	} else {
		mw, mh := lim.MaxW, lim.MaxH
		if mw > 0 && float64(w) > float64(mw) {
			scale = math.Min(scale, float64(mw)/float64(w))
		}
		if mh > 0 && float64(h) > float64(mh) {
			scale = math.Min(scale, float64(mh)/float64(h))
		}
	}
	if scale >= 1 {
		return img
	}
	return scaleImage(img, scale)
}

func scaleImage(img *image.RGBA, scale float64) *image.RGBA {
	b := img.Bounds()
	nw := maxInt(1, int(math.Round(float64(b.Dx())*scale)))
	nh := maxInt(1, int(math.Round(float64(b.Dy())*scale)))
	if nw == b.Dx() && nh == b.Dy() {
		return img
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, xdraw.Src, nil)
	return dst
}

// --- Encoders ---------------------------------------------------------------

type encoded struct {
	data []byte
	ext  string
	mime string
}

// encoder is the strategy: cwebp when available, pure Go otherwise.
// lossless is optional and non-nil only when the encoder can emit lossless
// WebP (cwebp); the pure-Go fallback uses PNG for lossless candidates.
type encoder struct {
	name     string
	encode   func(img *image.RGBA, alpha bool, quality int) (encoded, error)
	lossless func(img *image.RGBA) (encoded, error)
	webp     func(img *image.RGBA, alpha bool, quality int) (encoded, error)
	webpName string
}

var (
	encMu      sync.Mutex
	cachedEnc  *encoder
	cwebpPath  string
	cwebpKnown bool
)

// SetCWebPPath pins the cwebp executable (tests, or a bundled binary). An
// empty string resets detection.
func SetCWebPPath(path string) {
	encMu.Lock()
	defer encMu.Unlock()
	cachedEnc = nil
	cwebpKnown = true
	cwebpPath = path
}

// ResetEncoderDetection forgets the cached strategy (tests).
func ResetEncoderDetection() {
	encMu.Lock()
	defer encMu.Unlock()
	cachedEnc = nil
	cwebpKnown = false
	cwebpPath = ""
}

// ActiveEncoderName reports which encoder Optimize would use right now:
// "cwebp" when the libwebp-tools binary is on PATH, "go-fallback" otherwise.
func ActiveEncoderName() string { return ActiveEncoderPresetName() }

// ActiveEncoder returns the cached encoder strategy.
func ActiveEncoder() *encoder {
	encMu.Lock()
	defer encMu.Unlock()
	if cachedEnc != nil {
		return cachedEnc
	}
	path := cwebpPath
	if !cwebpKnown || path != "" {
		if path == "" {
			path = findCWebP()
		}
		if path != "" {
			probe := probeCWebP(path)
			if probe {
				enc := cwebpEncoder(path)
				cachedEnc = &encoder{name: "cwebp", encode: enc, webp: enc, webpName: "cwebp", lossless: cwebpLosslessEncoder(path)}
				cwebpKnown = true
				cwebpPath = path
				return cachedEnc
			}
		}
		cwebpKnown = true
		cwebpPath = ""
	}
	// Pillow's WebP encoder is used for player heads when cwebp is absent.
	if py, ok := findPillowWebP(); ok {
		cachedEnc = &encoder{name: "go-fallback", encode: goFallbackEncoder, webp: pythonWebPEncoder(py), webpName: "pillow-webp"}
		return cachedEnc
	}
	cachedEnc = &encoder{name: "go-fallback", encode: goFallbackEncoder}
	return cachedEnc
}

// ForceFallbackEncoder makes Optimize use the pure-Go path (tests, and
// environments without libwebp).
func ForceFallbackEncoder() {
	encMu.Lock()
	defer encMu.Unlock()
	cachedEnc = &encoder{name: "go-fallback", encode: goFallbackEncoder}
	cwebpKnown = true
	cwebpPath = ""
}

func findCWebP() string {
	if p, err := exec.LookPath("cwebp"); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		if p, err := exec.LookPath("cwebp.exe"); err == nil {
			return p
		}
	}
	return ""
}

func probeCWebP(path string) bool {
	cmd := exec.Command(path, "-version")
	if err := cmd.Run(); err != nil {
		return false
	}
	return true
}

const pillowWebPScript = `import sys, io
from PIL import Image
w, h, q = int(sys.argv[1]), int(sys.argv[2]), int(sys.argv[3])
alpha = sys.argv[4] == '1'
im = Image.frombytes('RGBA', (w, h), sys.stdin.buffer.read())
if not alpha:
    im = im.convert('RGB')
buf = io.BytesIO()
im.save(buf, 'WEBP', quality=q, method=6)
sys.stdout.buffer.write(buf.getvalue())
`

// findPillowWebP locates a Python interpreter with Pillow WebP support. It is
// an optional encoder for player-head crops (cwebp is preferred).
func findPillowWebP() (string, bool) {
	candidates := []string{"python", "python3", "py"}
	if runtime.GOOS == "windows" {
		candidates = append([]string{`C:\python\pyvenv\Scripts\python.exe`}, candidates...)
	}
	for _, name := range candidates {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		if err := exec.Command(path, "-c", "from PIL import features; raise SystemExit(0 if features.check('webp') else 1)").Run(); err == nil {
			return path, true
		}
	}
	return "", false
}

func pythonWebPEncoder(path string) func(*image.RGBA, bool, int) (encoded, error) {
	return func(img *image.RGBA, alpha bool, quality int) (encoded, error) {
		b := img.Bounds()
		a := "0"
		if alpha {
			a = "1"
		}
		cmd := exec.Command(path, "-c", pillowWebPScript, strconv.Itoa(b.Dx()), strconv.Itoa(b.Dy()), strconv.Itoa(quality), a)
		cmd.Stdin = bytes.NewReader(img.Pix)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return encoded{}, fmt.Errorf("pillow webp: %v: %s", err, strings.TrimSpace(stderr.String()))
		}
		if stdout.Len() < 12 || string(stdout.Bytes()[:4]) != "RIFF" || string(stdout.Bytes()[8:12]) != "WEBP" {
			return encoded{}, fmt.Errorf("pillow webp: invalid output")
		}
		return encoded{data: stdout.Bytes(), ext: ".webp", mime: "image/webp"}, nil
	}
}

// cwebpEncoder shells out to libwebp: PNG in (so alpha survives), WebP out.
func cwebpEncoder(path string) func(*image.RGBA, bool, int) (encoded, error) {
	return func(img *image.RGBA, alpha bool, quality int) (encoded, error) {
		var pngBuf bytes.Buffer
		if err := png.Encode(&pngBuf, img); err != nil {
			return encoded{}, err
		}
		dir, err := os.MkdirTemp("", "cwebp-*")
		if err != nil {
			return encoded{}, err
		}
		defer os.RemoveAll(dir)
		in := filepath.Join(dir, "in.png")
		out := filepath.Join(dir, "out.webp")
		if err := os.WriteFile(in, pngBuf.Bytes(), 0o600); err != nil {
			return encoded{}, err
		}
		args := []string{"-quiet", "-q", fmt.Sprint(quality), "-m", "6", "-mt", "-metadata", "none"}
		if !alpha {
			args = append(args, "-alpha_q", "100")
		} else {
			args = append(args, "-alpha_q", "90", "-alpha_filter", "best")
		}
		args = append(args, in, "-o", out)
		cmd := exec.Command(path, args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return encoded{}, fmt.Errorf("cwebp: %v: %s", err, strings.TrimSpace(stderr.String()))
		}
		data, err := os.ReadFile(out)
		if err != nil {
			return encoded{}, err
		}
		return encoded{data: data, ext: ".webp", mime: "image/webp"}, nil
	}
}

// cwebpLosslessEncoder writes lossless WebP (alpha preserved) through libwebp.
func cwebpLosslessEncoder(path string) func(*image.RGBA) (encoded, error) {
	return func(img *image.RGBA) (encoded, error) {
		var pngBuf bytes.Buffer
		if err := png.Encode(&pngBuf, img); err != nil {
			return encoded{}, err
		}
		dir, err := os.MkdirTemp("", "cwebp-*")
		if err != nil {
			return encoded{}, err
		}
		defer os.RemoveAll(dir)
		in := filepath.Join(dir, "in.png")
		out := filepath.Join(dir, "out.webp")
		if err := os.WriteFile(in, pngBuf.Bytes(), 0o600); err != nil {
			return encoded{}, err
		}
		args := []string{"-quiet", "-lossless", "-z", "6", "-m", "6", "-mt", "-metadata", "none", "-alpha_q", "100", in, "-o", out}
		cmd := exec.Command(path, args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return encoded{}, fmt.Errorf("cwebp lossless: %v: %s", err, strings.TrimSpace(stderr.String()))
		}
		data, err := os.ReadFile(out)
		if err != nil {
			return encoded{}, err
		}
		return encoded{data: data, ext: ".webp", mime: "image/webp"}, nil
	}
}

// goFallbackEncoder is the dependency-free path: JPEG for opaque images and
// palette-reduced PNG for alpha. It keeps the app working on a bare machine
// without libwebp installed.
func goFallbackEncoder(img *image.RGBA, alpha bool, quality int) (encoded, error) {
	if !alpha {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
			return encoded{}, err
		}
		return encoded{data: buf.Bytes(), ext: ".jpg", mime: "image/jpeg"}, nil
	}
	// Palette size follows the quality ladder so every step gets smaller.
	pal := quantize(img, paletteSize(quality))
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	// A paletted image has a zero-offset origin: encoding it as <img> (also
	// *image.Paletted, but with bounds at 0,0) is byte-for-byte identical.
	if bw, bh := img.Bounds().Dx(), img.Bounds().Dy(); pal.Bounds().Dx() == bw && pal.Bounds().Dy() == bh && pal.Bounds().Min.X == 0 && pal.Bounds().Min.Y == 0 {
		if err := enc.Encode(&buf, pal); err != nil {
			return encoded{}, err
		}
	} else if err := enc.Encode(&buf, pal); err != nil {
		return encoded{}, err
	}
	// Files with real transparency must stay alpha-capable (logos, cutouts).
	if pngHasTransparency(buf.Bytes()) {
		return encoded{data: buf.Bytes(), ext: ".png", mime: "image/png"}, nil
	}
	// Nothing is actually transparent: an opaque JPEG is far smaller than a
	// full RGBA PNG, so use it.
	var jbuf bytes.Buffer
	if err := jpeg.Encode(&jbuf, img, &jpeg.Options{Quality: quality}); err != nil {
		return encoded{}, err
	}
	return encoded{data: jbuf.Bytes(), ext: ".jpg", mime: "image/jpeg"}, nil
}

func paletteSize(quality int) int {
	switch {
	case quality >= 80:
		return 256
	case quality >= 75:
		return 128
	case quality >= 70:
		return 64
	case quality >= 65:
		return 32
	default:
		return 16
	}
}

// quantize builds a palette image by binning colours into a coarse RGB cube
// (and a small alpha ladder), then picking the bin's most representative
// colour. It is fast, deterministic and dependency-free.
func quantize(img *image.RGBA, maxColors int) *image.Paletted {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	bits := 4
	for (1<<bits)*(1<<bits)*(1<<bits) > maxColors*8 {
		bits--
	}
	shift := uint(8 - bits)
	shiftA := uint(5) // 32 alpha levels
	nbins := 1 << (bits * 3)
	// Fixed-size accumulators make the output independent of map ordering:
	// the same input always yields the same palette and indices.
	type acc struct{ r, g, b, a, n uint64 }
	bins := make([]acc, nbins)
	alphaBins := [33]uint64{}
	for y := 0; y < h; y++ {
		row := img.Pix[y*img.Stride:]
		for x := 0; x < w; x++ {
			i := x * 4
			key := int(row[i]>>shift)<<(bits*2) | int(row[i+1]>>shift)<<bits | int(row[i+2]>>shift)
			e := &bins[key]
			e.r += uint64(row[i])
			e.g += uint64(row[i+1])
			e.b += uint64(row[i+2])
			e.a += uint64(row[i+3])
			e.n++
			alphaBins[row[i+3]>>shiftA]++
		}
	}
	type entry struct {
		key        int
		r, g, b, a uint8
		weight     uint64
	}
	entries := make([]entry, 0, nbins)
	for k := 0; k < nbins; k++ {
		e := bins[k]
		if e.n == 0 {
			continue
		}
		entries = append(entries, entry{key: k, r: uint8(e.r / e.n), g: uint8(e.g / e.n), b: uint8(e.b / e.n), a: uint8(e.a / e.n), weight: e.n})
	}
	// Keep the most-weighted bins (ties broken by key for determinism).
	if len(entries) > maxColors {
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].weight != entries[j].weight {
				return entries[i].weight > entries[j].weight
			}
			return entries[i].key < entries[j].key
		})
		entries = entries[:maxColors]
	}
	palette := make(color.Palette, 0, len(entries))
	// Lookup from a quantized (rgb, alpha-level) key to the palette index.
	levels := 33
	lookup := make([]uint8, nbins*levels)
	for i := range lookup {
		lookup[i] = 0xFF
	}
	alphaLevelIndex := func(a uint8) int {
		lv := int(a >> shiftA)
		if lv >= 32 {
			lv = 31
		}
		return lv
	}
	// Approximate alpha for each palette entry; the entry nearest in RGB
	// wins, with the alpha level only breaking ties so the result stays
	// deterministic.
	if alphaBins[0] > 0 {
		// Fully transparent pixels are a dedicated entry (palettes hold at
		// most 256 colours, so it replaces one bin).
		palette = append(palette, color.RGBA{A: 0})
		for k := 0; k < nbins; k++ {
			lookup[k*levels] = 0
		}
		if len(entries) == maxColors {
			entries = entries[:maxColors-1]
		}
	}
	for _, e := range entries {
		idx := uint8(len(palette))
		palette = append(palette, color.RGBA{R: e.r, G: e.g, B: e.b, A: e.a})
		lv := alphaLevelIndex(e.a)
		if lookup[e.key*levels+lv] == 0xFF {
			lookup[e.key*levels+lv] = idx
		}
	}
	// Fill missing (bin, level) keys with the nearest palette colour.
	for k := 0; k < nbins; k++ {
		for lv := 0; lv < 33; lv++ {
			if lookup[k*levels+lv] != 0xFF {
				continue
			}
			r := uint8((k >> (bits * 2)) << shift)
			g := uint8(((k >> bits) & ((1 << bits) - 1)) << shift)
			bv := uint8((k & ((1 << bits) - 1)) << shift)
			lookup[k*levels+lv] = uint8(nearest(palette, color.RGBA{R: r, G: g, B: bv, A: uint8(lv << shiftA)}))
		}
	}
	out := image.NewPaletted(image.Rect(0, 0, w, h), palette)
	for y := 0; y < h; y++ {
		row := img.Pix[y*img.Stride:]
		orow := out.Pix[y*out.Stride:]
		for x := 0; x < w; x++ {
			i := x * 4
			key := int(row[i]>>shift)<<(bits*2) | int(row[i+1]>>shift)<<bits | int(row[i+2]>>shift)
			orow[x] = lookup[key*levels+minInt(alphaLevelIndex(row[i+3]), 32)]
		}
	}
	return out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func nearest(p color.Palette, c color.RGBA) int {
	best, bestD := 0, int64(math.MaxInt64)
	for i, pv := range p {
		pr, pg, pb, pa := rgba8(pv)
		dr, dg, db, da := int64(c.R)-int64(pr), int64(c.G)-int64(pg), int64(c.B)-int64(pb), int64(c.A)-int64(pa)
		d := dr*dr + dg*dg + db*db + da*da
		if d < bestD {
			best, bestD = i, d
		}
	}
	return best
}

func rgba8(c color.Color) (uint8, uint8, uint8, uint8) {
	r, g, b, a := c.RGBA()
	if a == 0 {
		return 0, 0, 0, 0
	}
	return uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), uint8(a >> 8)
}

// decodeImage decodes and, for JPEG, applies the EXIF orientation before the
// image is resized. All EXIF/ICC/XMP metadata is stripped by re-encoding.
func decodeImage(r io.Reader) (image.Image, string, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, "", err
	}
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	if format == "jpeg" {
		if o := jpegOrientation(data); o > 1 {
			img = applyOrientation(img, o)
		}
	}
	return img, format, nil
}

// applyOrientation bakes the EXIF orientation into pixels.
func applyOrientation(src image.Image, o int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	swap := o >= 5 && o <= 8
	nw, nh := w, h
	if swap {
		nw, nh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	srgba, ok := src.(*image.RGBA)
	if !ok {
		srgba = image.NewRGBA(b)
		draw.Draw(srgba, b, src, b.Min, draw.Src)
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch o {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			default:
				dx, dy = x, y
			}
			si := srgba.PixOffset(b.Min.X+x, b.Min.Y+y)
			di := dst.PixOffset(dx, dy)
			copy(dst.Pix[di:di+4], srgba.Pix[si:si+4])
		}
	}
	return dst
}

// jpegOrientation reads the EXIF Orientation tag (1..8) from a JPEG without
// any external dependency.
func jpegOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	i := 2
	for i+4 <= len(data) {
		if data[i] != 0xFF {
			i++
			continue
		}
		marker := data[i+1]
		if marker == 0xDA || marker == 0xD9 { // start of scan / end
			return 1
		}
		if i+4 > len(data) {
			return 1
		}
		size := int(data[i+2])<<8 | int(data[i+3])
		if size < 2 || i+2+size > len(data) {
			return 1
		}
		seg := data[i+4 : i+2+size]
		if marker == 0xE1 && len(seg) > 6 && string(seg[0:6]) == "Exif\x00\x00" {
			return parseTIFFOrientation(seg[6:])
		}
		i += 2 + size
	}
	return 1
}

func parseTIFFOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var le bool
	switch {
	case t[0] == 'I' && t[1] == 'I':
		le = true
	case t[0] == 'M' && t[1] == 'M':
		le = false
	default:
		return 1
	}
	u16 := func(off int) (int, bool) {
		if off+2 > len(t) {
			return 0, false
		}
		if le {
			return int(t[off]) | int(t[off+1])<<8, true
		}
		return int(t[off])<<8 | int(t[off+1]), true
	}
	u32 := func(off int) (int, bool) {
		if off+4 > len(t) {
			return 0, false
		}
		if le {
			return int(t[off]) | int(t[off+1])<<8 | int(t[off+2])<<16 | int(t[off+3])<<24, true
		}
		return int(t[off])<<24 | int(t[off+1])<<16 | int(t[off+2])<<8 | int(t[off+3]), true
	}
	ifd, ok := u32(4)
	if !ok {
		return 1
	}
	n, ok := u16(ifd)
	if !ok {
		return 1
	}
	for k := 0; k < n; k++ {
		off := ifd + 2 + k*12
		tag, ok := u16(off)
		if !ok {
			return 1
		}
		if tag == 0x0112 {
			v, ok := u16(off + 8)
			if !ok {
				return 1
			}
			if v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

type opaquer interface{ Opaque() bool }

// isOpaque reports whether an image has no transparent pixels.
func isOpaque(img image.Image) bool {
	if o, ok := img.(opaquer); ok {
		return o.Opaque()
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := img.At(x, y).RGBA()
			if a < 0xFFFF {
				return false
			}
		}
	}
	return true
}

// pngHasTransparency reports whether an encoded PNG palette contains a
// transparent entry.
func pngHasTransparency(data []byte) bool {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return true
	}
	return !isOpaque(img)
}

// keepOriginalsEnv mirrors KEEP_ORIGINALS for the CLI and the importer.
var (
	keepOriginalsOnce sync.Once
	keepOriginals     bool
)

// EnableKeepOriginalsFromEnv reads KEEP_ORIGINALS once.
func EnableKeepOriginalsFromEnv() {
	keepOriginalsOnce.Do(func() {
		v := strings.ToLower(strings.TrimSpace(os.Getenv("KEEP_ORIGINALS")))
		keepOriginals = v == "true" || v == "1" || v == "yes"
	})
}

// EnableKeepOriginals forces originals on (set by cmd serve).
func EnableKeepOriginals() {
	keepOriginalsOnce.Do(func() { keepOriginals = true })
}

// KeepOriginals reports whether raw uploads are preserved.
func KeepOriginals() bool { return keepOriginals }

// AvatarFromPortrait produces the 256x256 face-centered avatar icon from a
// full portrait. The returned bytes use the avatar budget.
func AvatarFromPortrait(src []byte, fx, fy float64) (Result, error) {
	img, format, err := decodeImage(bytes.NewReader(src))
	if err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	switch format {
	case "png", "jpeg", "gif", "webp":
	default:
		return Result{}, fmt.Errorf("%w: %s", ErrUnsupported, format)
	}
	base := toRGBA(img)
	if hasAlpha(base) {
		clearHiddenRGB(base)
	}
	head := resizeExact(cropHead(base, fx, fy), 256, 256)
	res := encodeImage(head, KindHeroAvatar, Limits[KindHeroAvatar], ActiveEncoder())
	if len(res.Bytes) == 0 {
		return Result{}, ErrEncoder
	}
	res.SourceBytes = len(src)
	return res, nil
}
