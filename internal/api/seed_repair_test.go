package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestStaleCatalogImagesAreRepaired simulates an older data directory whose
// hero images point at files this build no longer ships; startup restores the
// bundled portraits.
func TestStaleCatalogImagesAreRepaired(t *testing.T) {
	env := newTestEnv(t, "", 5)
	dir := env.dir
	env.close()

	stale := `[{"id":1,"name":"Miya","role":"Marksman","tier":"C","img":"heroes/Old_Miya.png"},
	           {"id":2,"name":"Balmond","role":"Fighter","tier":"B","img":"/assets/bb/bb.jpg"}]`
	if err := os.WriteFile(filepath.Join(dir, "heroes.json"), []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(dir, "seed-art.version"))

	env2 := newTestEnvAt(t, dir)
	heroes := env2.svc.Heroes()
	if len(heroes) != 2 {
		t.Fatalf("heroes = %d", len(heroes))
	}
	for _, h := range heroes {
		if !strings.HasPrefix(h.Avatar, "/assets/") || !strings.HasPrefix(h.Portrait, "/assets/") {
			t.Errorf("%s was not repaired: avatar=%q portrait=%q", h.Name, h.Avatar, h.Portrait)
		}
	}
}

// TestSecondStartKeepsOperatorImages ensures a restart never overwrites an
// image the operator uploaded.
func TestSecondStartKeepsOperatorImages(t *testing.T) {
	env := newTestEnv(t, "", 5)
	dir := env.dir
	// A real upload through the editor pipeline, like the admin does.
	src, err := os.ReadFile(filepath.Join("..", "..", "web", "site", "seed", "players", "blue1.png"))
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	url, err := env.svc.SaveImageBytes(src, KindHeroAvatar)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	heroes := env.svc.Heroes()
	custom := heroes[0]
	custom.Avatar = url
	custom.Portrait = url
	custom.Img = url
	if _, err := env.svc.UpdateHero(custom); err != nil {
		t.Fatalf("update: %v", err)
	}
	env.close()

	env2 := newTestEnvAt(t, dir)
	for _, h := range env2.svc.Heroes() {
		if h.ID == custom.ID {
			if h.Avatar != url {
				t.Errorf("restart overwrote the operator image: %q != %q", h.Avatar, url)
			}
			return
		}
	}
	t.Fatal("hero not found after restart")
}
