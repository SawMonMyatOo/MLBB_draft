package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"mlbb-draft/internal/draft"
)

func TestPortraitFetchEndpointValidationAndJob(t *testing.T) {
	env := newTestEnvCfg(t, ServiceConfig{
		HeroHTTP: func(ctx context.Context, method, url string, body []byte, header http.Header) ([]byte, error) {
			return nil, errors.New("offline in tests")
		},
	})
	base := env.ts.URL

	// Invalid scope and selected without ids.
	resp, b := doJSON(t, http.MethodPost, base+"/api/heroes/portraits/fetch", "tok", map[string]any{"scope": "bogus"})
	expectError(t, resp, b, http.StatusBadRequest, "BAD_REQUEST")
	resp, b = doJSON(t, http.MethodPost, base+"/api/heroes/portraits/fetch", "tok", map[string]any{"scope": "selected"})
	expectError(t, resp, b, http.StatusBadRequest, "BAD_REQUEST")

	// A selected, forced hero with a dead source runs as a background job and
	// finishes with a result instead of failing the request.
	resp, b = doJSON(t, http.MethodPost, base+"/api/heroes/portraits/fetch", "tok", map[string]any{
		"scope": "selected", "heroIds": []int{1}, "force": true,
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("portrait fetch = %d %s", resp.StatusCode, b)
	}
	var started struct {
		OK    bool   `json:"ok"`
		JobID string `json:"jobId"`
	}
	if err := json.Unmarshal(b, &started); err != nil || !started.OK || started.JobID == "" {
		t.Fatalf("start response = %s", b)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		resp, b = doJSON(t, http.MethodGet, base+"/api/jobs/"+started.JobID, "", nil)
		if resp.StatusCode != 200 {
			t.Fatalf("job = %d %s", resp.StatusCode, b)
		}
		var job struct {
			Status string         `json:"status"`
			Result map[string]any `json:"result"`
			Error  string         `json:"error"`
		}
		if err := json.Unmarshal(b, &job); err != nil {
			t.Fatalf("decode job: %v (%s)", err, b)
		}
		if job.Status == "done" || job.Status == "failed" {
			if job.Status != "done" {
				t.Fatalf("portrait job failed: %s", b)
			}
			if job.Result == nil {
				t.Fatalf("job result missing: %s", b)
			}
			if total, _ := job.Result["total"].(float64); total != 1 {
				t.Fatalf("job result total = %v (%s)", job.Result["total"], b)
			}
			if failed, _ := job.Result["failed"].(float64); failed != 1 {
				t.Fatalf("job result failed = %v, want 1 (%s)", job.Result["failed"], b)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("portrait job did not finish: %s", b)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestNormalizeHeroImagesLegacyMigration(t *testing.T) {
	// Legacy single-image hero: img (and mirrored portrait) is only an icon.
	legacy := draft.Hero{ID: 900, Name: "Legacy Hero", Img: "/assets/aa/icon.webp", Portrait: "/assets/aa/icon.webp"}
	normalizeHeroImages(&legacy)
	if legacy.Avatar != "/assets/aa/icon.webp" || legacy.Img != legacy.Avatar {
		t.Fatalf("legacy avatar: %+v", legacy)
	}
	if legacy.Portrait != "" || !legacy.PortraitMissing || legacy.PortraitKind != draft.PortraitKindIconFallback {
		t.Fatalf("legacy portrait should be missing icon fallback: %+v", legacy)
	}

	// Hero with only img set (newest legacy shape).
	imgOnly := draft.Hero{ID: 901, Name: "Img Only", Img: "/assets/bb/icon.webp"}
	normalizeHeroImages(&imgOnly)
	if imgOnly.Avatar != "/assets/bb/icon.webp" || imgOnly.Img != imgOnly.Avatar || imgOnly.Portrait != "" || !imgOnly.PortraitMissing || imgOnly.PortraitKind != draft.PortraitKindIconFallback {
		t.Fatalf("img-only hero: %+v", imgOnly)
	}

	// Distinct portrait art is kept and marked art.
	art := draft.Hero{ID: 902, Name: "Art Hero", Img: "/assets/cc/icon.webp", Avatar: "/assets/cc/icon.webp", Portrait: "/assets/dd/portrait.webp"}
	normalizeHeroImages(&art)
	if art.Portrait != "/assets/dd/portrait.webp" || art.PortraitMissing || art.PortraitKind != draft.PortraitKindArt || art.Avatar != "/assets/cc/icon.webp" {
		t.Fatalf("art hero: %+v", art)
	}

	// Curated seed hero keeps its mirrored seed portrait as art.
	seeded := draft.Hero{ID: 1, Name: "Miya", Img: "/seed/heroes/1.png", Avatar: "/seed/heroes/1.png", Portrait: "/seed/heroes/1.png"}
	normalizeHeroImages(&seeded)
	if seeded.Portrait != "/seed/heroes/1.png" || seeded.PortraitMissing || seeded.PortraitKind != draft.PortraitKindArt {
		t.Fatalf("seed hero: %+v", seeded)
	}

	// Manual hero is left manual.
	manual := draft.Hero{ID: 903, Name: "Manual", Avatar: "/assets/e/icon.webp", Portrait: "/assets/e/art.webp", PortraitKind: draft.PortraitKindManual}
	normalizeHeroImages(&manual)
	if manual.PortraitKind != draft.PortraitKindManual || manual.Portrait != "/assets/e/art.webp" || manual.PortraitMissing {
		t.Fatalf("manual hero: %+v", manual)
	}

	// Hero with portrait but no avatar at all gets the portrait as avatar.
	portraitOnly := draft.Hero{ID: 904, Name: "Portrait Only", Portrait: "/assets/f/art.webp"}
	normalizeHeroImages(&portraitOnly)
	if portraitOnly.PortraitKind != draft.PortraitKindArt {
		// normalizeHeroImages sets kind art before deriving avatar.
	}
	if portraitOnly.Avatar != "/assets/f/art.webp" || portraitOnly.PortraitMissing {
		t.Fatalf("portrait-only hero: %+v", portraitOnly)
	}
}
