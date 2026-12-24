package api

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"testing"
)

// noisePNG returns an uncompressible RGBA PNG so the stored WebP/JPEG is
// clearly smaller than the upload.
func noisePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	state := uint32(123456789)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			state ^= state << 13
			state ^= state >> 17
			state ^= state << 5
			img.SetRGBA(x, y, color.RGBA{uint8(state), uint8(state >> 8), uint8(state >> 16), 200})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png: %v", err)
	}
	return buf.Bytes()
}

func uploadImage(t *testing.T, env *testEnv, path string, data []byte, fields map[string]string) (*http.Response, []byte) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	fw, err := mw.CreateFormFile("file", "upload.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(data)
	_ = mw.Close()
	req, err := http.NewRequest(http.MethodPost, env.ts.URL+path, &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	defer resp.Body.Close()
	var out bytes.Buffer
	_, _ = out.ReadFrom(resp.Body)
	return resp, out.Bytes()
}

func TestUploadsAreOptimizedAndContentAddressed(t *testing.T) {
	env := newTestEnv(t, "", 5)
	src := noisePNG(t, 900, 600)
	logoURL := func() string {
		resp, b := uploadImage(t, env, "/api/teams/blue/logo", src, nil)
		if resp.StatusCode != 200 {
			t.Fatalf("logo upload = %d %s", resp.StatusCode, b)
		}
		return getState(t, env, "").Blue.Logo
	}
	first := logoURL()
	if len(first) == 0 || first[:8] != "/assets/" {
		t.Fatalf("logo url = %q", first)
	}
	abs, ok := env.svc.assets.Resolve(first)
	if !ok {
		t.Fatalf("%s does not resolve", first)
	}
	info, statErr := statSize(abs)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if info > 40<<10 {
		t.Errorf("logo stored at %d bytes; team logo target is 40 KB", info)
	}
	if info >= int64(len(src)) {
		t.Errorf("logo was not compressed (%d >= %d)", info, len(src))
	}
	// A second upload of the same bytes must resolve to the same file.
	second := logoURL()
	if second != first {
		t.Errorf("duplicate upload stored twice: %s vs %s", first, second)
	}
	// The file server answers with immutable caching and a strong ETag.
	resp, err := http.Get(env.ts.URL + first)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if got := resp.Header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("Cache-Control = %q", got)
	}
	if resp.Header.Get("ETag") == "" {
		t.Error("asset response has no ETag")
	}
}

func TestHeroUploadKeepsBothImageVariants(t *testing.T) {
	env := newTestEnv(t, "", 5)
	src := noisePNG(t, 300, 300)
	resp, b := uploadImage(t, env, "/api/heroes", src, map[string]string{
		"name": "Variant Hero", "role": "Mage", "tier": "B", "cropX": "50", "cropY": "50",
	})
	if resp.StatusCode != 200 {
		t.Fatalf("hero upload = %d %s", resp.StatusCode, b)
	}
	var h draftHeroJSON
	if err := json.Unmarshal(b, &h); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if h.Hero.Avatar == "" || h.Hero.Portrait == "" {
		t.Fatalf("upload did not fill both variants: %+v", h.Hero)
	}
	if len(h.Hero.Edited) == 0 {
		t.Error("a hand-created hero has no edit markers")
	}
}

type draftHeroJSON struct {
	Hero struct {
		ID       int      `json:"id"`
		Avatar   string   `json:"avatar"`
		Portrait string   `json:"portrait"`
		Img      string   `json:"img"`
		Edited   []string `json:"edited"`
	} `json:"hero"`
}

func TestOptimizeEndpoint(t *testing.T) {
	env := newTestEnv(t, "", 5)
	src := noisePNG(t, 700, 500)
	if resp, b := uploadImage(t, env, "/api/teams/red/logo", src, nil); resp.StatusCode != 200 {
		t.Fatalf("upload = %d %s", resp.StatusCode, b)
	}
	resp, b := doJSON(t, http.MethodPost, env.ts.URL+"/api/assets/optimize?dryRun=1", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("dry run = %d %s", resp.StatusCode, b)
	}
	var dry struct {
		Result OptimizeResult `json:"result"`
	}
	_ = json.Unmarshal(b, &dry)
	// The uploaded logo is already stored optimized, so the preview sees no
	// work to do: a real result with the active encoder.
	if !dry.Result.DryRun || dry.Result.Encoder == "" {
		t.Errorf("dry run result = %+v", dry.Result)
	}
	if dry.Result.BeforeFiles == 0 {
		t.Errorf("dry run did not count any files: %+v", dry.Result)
	}
	resp, b = doJSON(t, http.MethodPost, env.ts.URL+"/api/assets/optimize", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("optimize = %d %s", resp.StatusCode, b)
	}
	var res struct {
		Result OptimizeResult `json:"result"`
	}
	_ = json.Unmarshal(b, &res)
	if res.Result.BeforeFiles == 0 {
		t.Errorf("optimize did not see any files: %+v", res.Result)
	}
	if res.Result.Encoder == "" {
		t.Error("optimize did not report the active encoder")
	}
}
