package api

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"mlbb-draft/internal/netfetch"
)

func testImageClient(t *testing.T, srv *httptest.Server) *netfetch.Client {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return netfetch.New(netfetch.Options{AllowPrivate: true, RootCAs: pool, Attempts: 1})
}

func decodeHeroResponse(t *testing.T, b []byte) draftHeroJSON {
	t.Helper()
	var out draftHeroJSON
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("decode hero response: %v (%s)", err, b)
	}
	return out
}

func assertAssetServesImage(t *testing.T, base, url string) {
	t.Helper()
	if !strings.HasPrefix(url, "/assets/") {
		t.Fatalf("image URL %q is not a local /assets/ path", url)
	}
	resp, b := doReq(t, http.MethodGet, base+url, "", "", nil)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "image/") || len(b) == 0 {
		t.Fatalf("GET %s = %d %q (%d bytes)", url, resp.StatusCode, resp.Header.Get("Content-Type"), len(b))
	}
}

func TestManualHeroImageURLStoresAndReplacesBothVariants(t *testing.T) {
	env := newTestEnv(t, "", 5)
	src := noisePNG(t, 480, 780)
	imgSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(src)
	}))
	defer imgSrv.Close()
	env.svc.assets = env.svc.assets.WithDownloader(testImageClient(t, imgSrv))
	base := env.ts.URL

	// Create via JSON image URL (the admin's paste-a-link path).
	resp, b := doJSON(t, http.MethodPost, base+"/api/heroes", "", map[string]any{
		"name": "URL Imported", "role": "Marksman", "tier": "B", "imageUrl": imgSrv.URL + "/art.png",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create hero via image URL = %d %s", resp.StatusCode, b)
	}
	created := decodeHeroResponse(t, b)
	if created.Hero.Avatar == "" || created.Hero.Portrait == "" {
		t.Fatalf("image URL import did not fill both variants: %+v", created.Hero)
	}
	assertAssetServesImage(t, base, created.Hero.Avatar)
	assertAssetServesImage(t, base, created.Hero.Portrait)
	if created.Hero.Avatar == created.Hero.Portrait {
		t.Errorf("avatar and portrait should be separate optimized renditions: %q", created.Hero.Avatar)
	}
	var list struct {
		Heroes []struct {
			ID                 int    `json:"id"`
			Portrait           string `json:"portrait"`
			PortraitKind       string `json:"portraitKind"`
			PortraitMissing    bool   `json:"portraitMissing"`
			PortraitResolution *struct {
				W int `json:"w"`
				H int `json:"h"`
			} `json:"portraitResolution"`
		} `json:"heroes"`
	}
	_, hb := doJSON(t, http.MethodGet, base+"/api/heroes", "", nil)
	if err := json.Unmarshal(hb, &list); err != nil {
		t.Fatalf("decode heroes: %v", err)
	}
	found := false
	for _, h := range list.Heroes {
		if h.ID != created.Hero.ID {
			continue
		}
		found = true
		if h.PortraitKind != "manual" || h.PortraitMissing || h.Portrait != created.Hero.Portrait {
			t.Fatalf("portrait metadata = %+v", h)
		}
		if h.PortraitResolution == nil || h.PortraitResolution.W <= 0 || h.PortraitResolution.H <= 0 ||
			h.PortraitResolution.W > 1280 || h.PortraitResolution.H > 1280 {
			t.Fatalf("portrait resolution = %+v, want a stored ≤1280 px portrait", h.PortraitResolution)
		}
	}
	if !found {
		t.Fatalf("created hero %d not in /api/heroes", created.Hero.ID)
	}

	// Updating the same hero with another URL replaces both variants too.
	src2 := noisePNG(t, 420, 700)
	imgSrv2 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(src2)
	}))
	defer imgSrv2.Close()
	env.svc.assets = env.svc.assets.WithDownloader(testImageClient(t, imgSrv2))
	resp, b = doJSON(t, http.MethodPut, base+"/api/heroes/"+strconv.Itoa(created.Hero.ID), "", map[string]any{
		"name": "URL Imported", "role": "Marksman", "tier": "B", "imageUrl": imgSrv2.URL + "/art2.png",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update hero via image URL = %d %s", resp.StatusCode, b)
	}
	updated := decodeHeroResponse(t, b)
	if updated.Hero.Avatar == "" || updated.Hero.Portrait == "" || updated.Hero.Portrait == created.Hero.Portrait {
		t.Fatalf("update did not replace portrait: before=%+v after=%+v", created.Hero, updated.Hero)
	}
	assertAssetServesImage(t, base, updated.Hero.Avatar)
	assertAssetServesImage(t, base, updated.Hero.Portrait)
}

func TestManualHeroUploadReplacesExistingPortrait(t *testing.T) {
	env := newTestEnv(t, "", 5)
	base := env.ts.URL
	src := noisePNG(t, 500, 800)
	// Miya (id 1) starts with a bundled seed portrait; uploading a manual
	// image must replace the avatar and portrait instead of keeping old art.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range map[string]string{
		"name": "Miya", "role": "Marksman", "tier": "S", "cropX": "50", "cropY": "50",
	} {
		_ = mw.WriteField(k, v)
	}
	fw, err := mw.CreateFormFile("file", "upload.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(src)
	_ = mw.Close()
	req, err := http.NewRequest(http.MethodPut, base+"/api/heroes/1", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("upload replace hero: %v", err)
	}
	defer r.Body.Close()
	var rb bytes.Buffer
	_, _ = rb.ReadFrom(r.Body)
	resp, b := r, rb.Bytes()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload replace hero = %d %s", resp.StatusCode, b)
	}
	updated := decodeHeroResponse(t, b)
	if !strings.HasPrefix(updated.Hero.Avatar, "/assets/") || !strings.HasPrefix(updated.Hero.Portrait, "/assets/") {
		t.Fatalf("upload did not replace both variants: %+v", updated.Hero)
	}
	if updated.Hero.Avatar == updated.Hero.Portrait {
		t.Errorf("upload avatar and portrait should be separate optimized renditions: %q", updated.Hero.Avatar)
	}
	assertAssetServesImage(t, base, updated.Hero.Avatar)
	assertAssetServesImage(t, base, updated.Hero.Portrait)
}
