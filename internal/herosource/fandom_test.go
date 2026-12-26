package herosource

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestParseFandomRenderedTable(t *testing.T) {
	heroes, err := ParseFandomHTML(fixture(t, "fandom_rendered_table.json"), "https://mobile-legends.fandom.com")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(heroes) != 3 {
		t.Fatalf("parsed %d heroes, want 3 (the header row is skipped)", len(heroes))
	}
	byName := map[string]RemoteHero{}
	for _, h := range heroes {
		byName[h.Name] = h
	}
	miya, ok := byName["Miya"]
	if !ok {
		t.Fatal("Miya missing")
	}
	if strings.Join(miya.Roles, ",") != "Marksman" {
		t.Errorf("Miya roles = %v", miya.Roles)
	}
	if strings.Join(miya.Lanes, ",") != "Gold" {
		t.Errorf("Miya lanes = %v", miya.Lanes)
	}
	if !strings.Contains(miya.AvatarURL, "scale-to-width-down/256") {
		t.Errorf("Miya avatar was not upgraded to a larger thumbnail: %q", miya.AvatarURL)
	}
	alice := byName["Alice"]
	if strings.Join(alice.Roles, "-") != "Tank-Mage" {
		t.Errorf("Alice roles = %v", alice.Roles)
	}
	if strings.Join(alice.Lanes, ",") != "EXP" && strings.Join(alice.Lanes, ",") != "EXP,Mid" {
		t.Errorf("Alice lanes = %v", alice.Lanes)
	}
	// Lazy-loaded row: real URL comes from data-src, not the data: placeholder.
	if !strings.Contains(alice.AvatarURL, "Hero041-icon.png/revision/latest/scale-to-width-down/256") {
		t.Errorf("Alice lazy avatar not resolved to real image: %q", alice.AvatarURL)
	}
	if strings.HasPrefix(strings.ToLower(alice.AvatarURL), "data:") {
		t.Errorf("Alice avatar kept data: placeholder: %q", alice.AvatarURL)
	}
	balmond := byName["Balmond"]
	if len(balmond.Roles) != 1 || balmond.Roles[0] != "Fighter" {
		t.Errorf("Balmond roles = %v", balmond.Roles)
	}
	if balmond.AvatarURL != "https://static.wikia.nocookie.net/mobile-legends/images/9/93/Hero021-card.png" {
		t.Errorf("Balmond (protocol-safe URL) avatar = %q", balmond.AvatarURL)
	}
}

func TestFandomFollowsTranscludedTemplate(t *testing.T) {
	// The list page only transcludes a template; the adapter must follow it
	// to the rendered table.
	rendered := fixture(t, "fandom_rendered_table.json")
	transclusion := []byte(`{"parse":{"title":"List of heroes","wikitext":"{{List of heroes}}"}}`)
	var calls []string
	f := NewFandom(Options{BaseURL: "https://wiki.example"}, func(ctx context.Context, url string) ([]byte, error) {
		calls = append(calls, url)
		switch {
		case strings.Contains(url, "action=parse&prop=text"):
			return rendered, nil
		case strings.Contains(url, "prop=wikitext&page=List%20of%20heroes"):
			return transclusion, nil
		case strings.Contains(url, "prop=wikitext&page=Template:List%20of%20heroes") ||
			strings.Contains(url, "prop=wikitext&page=List%20of%20heroes"):
			return []byte(`{"parse":{"wikitext":"{{List of heroes table lite|top}}"}}`), nil
		default:
			return nil, errors.New("unexpected URL " + url)
		}
	})
	heroes, err := f.List(context.Background())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(heroes) != 3 {
		t.Fatalf("followed %d calls and parsed %d heroes", len(calls), len(heroes))
	}
	if !strings.Contains(strings.Join(calls, " "), "prop=text") {
		t.Error("the adapter never requested the rendered HTML")
	}
}

func TestFandomDetailAndMissing(t *testing.T) {
	rendered := fixture(t, "fandom_rendered_table.json")
	f := NewFandom(Options{BaseURL: "https://wiki.example"}, func(ctx context.Context, url string) ([]byte, error) {
		return rendered, nil
	})
	d, err := f.Detail(context.Background(), "fandom:Miya")
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if d.Name != "Miya" || d.SplashURL == "" {
		t.Errorf("detail = %+v", d)
	}
	if _, err := f.Detail(context.Background(), "fandom:Nobody"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing detail: %v", err)
	}
}

func TestOfficialAdapterUsesConfiguredEndpointAndHeaders(t *testing.T) {
	raw := fixture(t, "official_list_full.json")
	var gotURL string
	var gotBody string
	o := NewOfficial(Options{Endpoint: "https://fake.example/api/gms/source/1/2", ActID: "2", AppID: "1", Auth: "tok"},
		func(ctx context.Context, url string, body []byte) ([]byte, error) {
			gotURL = url
			gotBody = string(body)
			return raw, nil
		})
	if !o.Configured() {
		t.Fatal("explicit endpoint not treated as configured")
	}
	heroes, err := o.List(context.Background())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(heroes) != 133 || gotURL != "https://fake.example/api/gms/source/1/2" {
		t.Fatalf("list used %q (%d heroes)", gotURL, len(heroes))
	}
	if !strings.Contains(gotBody, "hero.data.smallmap") {
		t.Error("official list request does not ask for the icon field")
	}
	d, err := o.Detail(context.Background(), "official:133")
	if err != nil || d.Name != "Hirara" {
		t.Fatalf("detail: %+v %v", d, err)
	}
	if _, err := o.Detail(context.Background(), "official:99999"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown detail: %v", err)
	}
	_ = fmt.Sprint()
}
