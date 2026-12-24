package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mlbb-draft/internal/store"
)

// writeLegacyAsset stores an oversized PNG the way an older version did and
// points the blue team logo at it.
func writeLegacyAsset(t *testing.T, dir string) (string, int) {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	// Uncompressible noise: exactly what a legacy base64 PNG looked like.
	img := image.NewRGBA(image.Rect(0, 0, 900, 600))
	seed := uint32(987654321)
	for y := 0; y < 600; y++ {
		for x := 0; x < 900; x++ {
			seed ^= seed << 13
			seed ^= seed >> 17
			seed ^= seed << 5
			img.SetRGBA(x, y, color.RGBA{uint8(seed), uint8(seed >> 8), uint8(seed >> 16), 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	sum := strings.Repeat("ab", 32)
	rel := filepath.Join(sum[:2], sum+".png")
	if err := os.MkdirAll(filepath.Join(st.AssetsDir(), sum[:2]), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.AssetsDir(), rel), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	urlPath := "/assets/" + sum[:2] + "/" + sum + ".png"
	state, err := st.LoadState()
	if err != nil {
		t.Fatal(err)
	}
	state.Blue.Logo = urlPath
	if err := st.SaveState(state); err != nil {
		t.Fatal(err)
	}
	_ = st.Flush()
	return urlPath, buf.Len()
}

func TestRunOptimizeCLI(t *testing.T) {
	dir := t.TempDir()
	oldURL, oldSize := writeLegacyAsset(t, dir)

	var out, errOut bytes.Buffer
	if code := run([]string{"optimize", "--data", dir, "--dry-run"}, &out, &errOut); code != 0 {
		t.Fatalf("dry run exit = %d, stderr = %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "dry run") || !strings.Contains(out.String(), "before") {
		t.Errorf("dry-run output is missing the before/after table:\n%s", out.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run([]string{"optimize", "--data", dir}, &out, &errOut); code != 0 {
		t.Fatalf("optimize exit = %d, stderr = %s", code, errOut.String())
	}
	text := out.String()
	for _, want := range []string{"encoder:", "before", "after", "saved:"} {
		if !strings.Contains(text, want) {
			t.Errorf("optimize output is missing %q:\n%s", want, text)
		}
	}
	// The reference was rewritten to the new content-addressed file.
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	state, err := st.LoadState()
	if err != nil {
		t.Fatal(err)
	}
	if state.Blue.Logo == oldURL {
		t.Fatal("state still points at the legacy image")
	}
	if !strings.HasPrefix(state.Blue.Logo, "/assets/") {
		t.Errorf("logo = %q", state.Blue.Logo)
	}
	abs := filepath.Join(st.AssetsDir(), filepath.FromSlash(strings.TrimPrefix(state.Blue.Logo, "/assets/")))
	info, statErr := os.Stat(abs)
	if statErr != nil {
		t.Fatalf("optimized file missing: %v", statErr)
	}
	if info.Size() >= int64(oldSize) {
		t.Errorf("optimized logo is %d bytes; original was %d", info.Size(), oldSize)
	}
}
