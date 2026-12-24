package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mlbb-draft/internal/draft"
)

func TestRunHelpAndUnknownCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"help"}, &out, &errOut); code != 0 {
		t.Fatalf("help exit = %d, want 0", code)
	}
	for _, want := range []string{"serve", "migrate", "import-heroes", "optimize", "backup", "restore"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("help output is missing %q:\n%s", want, out.String())
		}
	}
	if code := run(nil, &out, &errOut); code != 2 {
		t.Errorf("no-args exit = %d, want 2", code)
	}
	errOut.Reset()
	if code := run([]string{"nonsense"}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "unknown command") {
		t.Errorf("unknown command exit = %d, stderr = %q", code, errOut.String())
	}
}

func TestRunImportHeroesCLI(t *testing.T) {
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "heroes.json")
	if err := os.WriteFile(src, []byte(`[
		{"name":"CLI Hero","role":"Mage","tier":"A","lanes":["Mid","Roam"]},
		{"name":"CLI Support","role":"Support","tier":"B","lanes":"Roam"}
	]`), 0o644); err != nil {
		t.Fatal(err)
	}

	// DATA_DIR is honoured when --data is omitted.
	data := filepath.Join(t.TempDir(), "data-from-env")
	t.Setenv("DATA_DIR", data)

	var out, errOut bytes.Buffer
	code := run([]string{"import-heroes", "--file", src, "--no-images"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("import-heroes exit = %d, stderr = %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "2 added") {
		t.Errorf("stdout missing added count:\n%s", out.String())
	}
	raw, err := os.ReadFile(filepath.Join(data, "heroes.json"))
	if err != nil {
		t.Fatalf("heroes.json not written under DATA_DIR: %v", err)
	}
	var heroes []draft.Hero
	if err := json.Unmarshal(raw, &heroes); err != nil {
		t.Fatalf("decode heroes.json: %v", err)
	}
	found := map[string]draft.Hero{}
	for _, h := range heroes {
		found[h.Name] = h
	}
	if h, ok := found["CLI Hero"]; !ok || h.Role != "Mage" || h.Tier != "A" || strings.Join(h.Lanes, ",") != "Mid,Roam" {
		t.Errorf("CLI Hero = %+v (present=%v), want Mage/A/[Mid Roam]", h, ok)
	}
	if h, ok := found["CLI Support"]; !ok || h.Role != "Support" || h.Tier != "B" || strings.Join(h.Lanes, ",") != "Roam" {
		t.Errorf("CLI Support = %+v (present=%v), want Support/B/[Roam]", h, ok)
	}

	// Re-running reports that nothing changed.
	out.Reset()
	errOut.Reset()
	if code := run([]string{"import-heroes", "--source", src, "--no-images"}, &out, &errOut); code != 0 {
		t.Fatalf("second import-heroes exit = %d, stderr = %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "already up to date") || !strings.Contains(out.String(), "0 added") {
		t.Errorf("second run output unexpected:\n%s", out.String())
	}

	// Dry run on a fresh dir writes nothing and says so.
	fresh := filepath.Join(t.TempDir(), "dry-data")
	out.Reset()
	errOut.Reset()
	if code := run([]string{"import-heroes", "--data", fresh, "--source", src, "--no-images", "--dry-run"}, &out, &errOut); code != 0 {
		t.Fatalf("dry-run exit = %d, stderr = %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "dry run: nothing written") {
		t.Errorf("dry-run output missing notice:\n%s", out.String())
	}
	if _, statErr := os.Stat(fresh); !os.IsNotExist(statErr) {
		t.Errorf("dry run created %s", fresh)
	}

	// Errors exit 1 and print a prefixed message.
	out.Reset()
	errOut.Reset()
	if code := run([]string{"import-heroes", "--data", data, "--source", filepath.Join(srcDir, "missing.json")}, &out, &errOut); code != 1 {
		t.Errorf("missing source exit = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "import-heroes:") {
		t.Errorf("stderr missing prefix: %q", errOut.String())
	}
}
