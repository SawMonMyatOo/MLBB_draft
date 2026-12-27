package frame

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestDefaultProfileIsValid(t *testing.T) {
	p := DefaultProfile()
	if p.ID != DefaultProfileID {
		t.Fatalf("id = %q", p.ID)
	}
	if err := Validate(p); err != nil {
		t.Fatalf("default profile invalid: %v", err)
	}
	if p.Canvas.Width != 1920 || p.Canvas.Height != 1080 {
		t.Fatalf("canvas = %+v", p.Canvas)
	}
	windows := 0
	types := map[string]int{}
	for _, el := range p.Elements {
		types[el.Type]++
		if el.Type == TypeWindow {
			windows++
		}
	}
	if windows != 1 {
		t.Fatalf("windows = %d", windows)
	}
	for _, typ := range []string{TypeWindow, TypeShape, TypeImage, TypeText, TypeTeamBlock, TypeScore, TypeGamePlate, TypeCasters, TypeMinimapFrame, TypePlayerHeads} {
		if types[typ] == 0 {
			t.Errorf("default profile has no %s element", typ)
		}
	}
	// A second call must return an independent copy.
	p2 := DefaultProfile()
	p2.Elements[0].Name = "changed"
	p2.Theme["blue"] = "#000000"
	if p.Elements[0].Name == "changed" || p.Theme["blue"] == "#000000" {
		t.Fatal("DefaultProfile shares mutable state between calls")
	}
	// The built-in v2 theme defaults to Aether / Ice Cyan.
	if p.Theme["trim"] != "#4FD8FF" || p.Theme["gold"] != "#4FD8FF" || p.Theme["base"] != "#0B1118" {
		t.Fatalf("default theme = %+v", p.Theme)
	}
	if p.Frame.TopHeight != 135 || p.Frame.BottomHeight != 96 || !p.Frame.LinkBottom {
		t.Fatalf("default frame = %+v", p.Frame)
	}
	win := elByID(t, &p, "window")
	if win.Y != 135 || win.H != 849 || win.W != 1920 || win.X != 0 {
		t.Fatalf("window = %+v", win)
	}
	if len(p.Protected) == 0 {
		t.Fatal("default protected zones missing")
	}
	for _, k := range ThemeKeys {
		if strings.TrimSpace(p.Theme[k]) == "" {
			t.Errorf("default theme is missing %s", k)
		}
	}
	// Prefer the display font for team names and numerals (Orbitron 0 looks
	// like an empty box at broadcast sizes).
	for _, id := range []string{"teamBlue", "teamRed", "scoreBlue", "scoreRed", "gamePlate"} {
		el := elByID(t, &p, id)
		if el.Style["fontFamily"] != "Chakra Petch" {
			t.Errorf("%s fontFamily = %v, want Chakra Petch", id, el.Style["fontFamily"])
		}
	}
}

func TestMigrateUpgradesLegacyDefaultTheme(t *testing.T) {
	// A frame.json written before the v2 Aether update: old palette + old element set.
	legacy := DefaultProfile()
	legacy.Theme = map[string]string{}
	for k, v := range previousDefaultTheme {
		legacy.Theme[k] = v
	}
	legacy.SchemaVersion = 1
	legacy.Elements = legacy.Elements[:3]
	out := Migrate(legacy)
	if out.Theme["trim"] == "" || out.Theme["base"] == "" {
		t.Fatalf("legacy theme not upgraded: %+v", out.Theme)
	}
	if out.SchemaVersion != SchemaVersion {
		t.Fatalf("schemaVersion = %d", out.SchemaVersion)
	}
	if len(out.Elements) <= 3 {
		t.Fatalf("legacy element set was not replaced by the bundled layout: %d", len(out.Elements))
	}
	if elByID(t, &out, "window").Type != TypeWindow {
		t.Fatal("upgraded profile lost the game window")
	}
	if out.Frame.TopHeight != 135 {
		t.Fatalf("frame=%+v", out.Frame)
	}
	// A recoloured custom v1 profile keeps its colours but is migrated to v2 structure.
	custom := DefaultProfile()
	custom.SchemaVersion = 1
	custom.Theme["blue"] = "#0000FF"
	custom.Elements = custom.Elements[:2]
	got := Migrate(custom)
	if got.Theme["blue"] != "#0000FF" {
		t.Fatalf("custom theme overwritten: %q", got.Theme["blue"])
	}
	if got.SchemaVersion != SchemaVersion {
		t.Fatalf("schema=%d", got.SchemaVersion)
	}
	if len(got.Protected) == 0 {
		t.Fatal("protected zones missing")
	}
}

func elByID(t *testing.T, p *Profile, id string) *Element {
	t.Helper()
	for i := range p.Elements {
		if p.Elements[i].ID == id {
			return &p.Elements[i]
		}
	}
	t.Fatalf("element %q not found", id)
	return nil
}

func addText(p *Profile, style map[string]any) {
	if style == nil {
		style = map[string]any{}
	}
	p.Elements = append(p.Elements, Element{
		ID: "t1", Type: TypeText, Name: "Title", Visible: true, Opacity: 1, Anchor: "top-left",
		W: 400, H: 60, Style: style,
	})
}

func validTable(t *testing.T) []struct {
	name   string
	mutate func(p *Profile)
	ok     bool
} {
	return []struct {
		name   string
		mutate func(p *Profile)
		ok     bool
	}{
		{"default", func(p *Profile) {}, true},
		{"png mode with custom frame", func(p *Profile) { p.Mode = "png"; p.CustomFrame = "m-123" }, true},
		{"png mode without frame", func(p *Profile) { p.Mode = "png" }, false},
		{"customFrame in theme mode", func(p *Profile) { p.CustomFrame = "m-1" }, false},
		{"unknown mode", func(p *Profile) { p.Mode = "video" }, false},
		{"no window", func(p *Profile) { p.Elements = p.Elements[1:] }, false},
		{"two windows", func(p *Profile) {
			w := p.Elements[0]
			w.ID = "window2"
			p.Elements = append(p.Elements, w)
		}, false},
		{"unknown element type", func(p *Profile) { p.Elements[1].Type = "video" }, false},
		{"duplicate element id", func(p *Profile) { p.Elements[2].ID = p.Elements[1].ID }, false},
		{"empty element id", func(p *Profile) { p.Elements[1].ID = "" }, false},
		{"negative width", func(p *Profile) { p.Elements[1].W = -1 }, false},
		{"opacity above 1", func(p *Profile) { p.Elements[1].Opacity = 1.5 }, false},
		{"opacity negative", func(p *Profile) { p.Elements[1].Opacity = -0.1 }, false},
		{"bad anchor", func(p *Profile) { p.Elements[1].Anchor = "middle" }, false},
		{"bad animIn", func(p *Profile) { p.Elements[1].AnimIn = "spin" }, false},
		{"bad animOut", func(p *Profile) { p.Elements[1].AnimOut = "explode" }, false},
		{"valid animations", func(p *Profile) { p.Elements[1].AnimIn = "slide-up"; p.Elements[1].AnimOut = "fade" }, true},
		{"missing theme key", func(p *Profile) { delete(p.Theme, "trim") }, false},
		{"empty theme value", func(p *Profile) { p.Theme["red"] = " " }, false},
		{"window zero size", func(p *Profile) { p.Elements[0].W = 0 }, false},
		{"window chamfer out of range", func(p *Profile) { p.Elements[0].Props["chamferTopLeft"] = 9999 }, false},
		{"text element valid", func(p *Profile) { addText(p, map[string]any{"fontSize": 48.0, "lineHeight": 1.6, "minSize": 24.0}) }, true},
		{"text fontSize too small", func(p *Profile) { addText(p, map[string]any{"fontSize": 2.0}) }, false},
		{"text fontSize too large", func(p *Profile) { addText(p, map[string]any{"fontSize": 900.0}) }, false},
		{"text minSize above fontSize", func(p *Profile) { addText(p, map[string]any{"fontSize": 32.0, "minSize": 64.0}) }, false},
		{"text lineHeight out of range", func(p *Profile) { addText(p, map[string]any{"lineHeight": 0.2}) }, false},
		{"text fontWeight out of range", func(p *Profile) { addText(p, map[string]any{"fontWeight": 50.0}) }, false},
		{"score bad style", func(p *Profile) { elByID(t, p, "scoreBlue").Props["style"] = "roman" }, false},
		{"score bad pip shape", func(p *Profile) { elByID(t, p, "scoreBlue").Props["shape"] = "star" }, false},
		{"score bad direction", func(p *Profile) { elByID(t, p, "scoreBlue").Props["direction"] = "left" }, false},
		{"game plate bad shape", func(p *Profile) { elByID(t, p, "gamePlate").Props["shape"] = "hex" }, false},
		{"casters bad mode", func(p *Profile) { elByID(t, p, "casters").Props["mode"] = "grid" }, false},
		{"team block bad layout", func(p *Profile) { elByID(t, p, "teamBlue").Props["layout"] = "sideways" }, false},
		{"image bad fit", func(p *Profile) { elByID(t, p, "logo.center").Props["fit"] = "tile" }, false},
		{"image focal out of range", func(p *Profile) { elByID(t, p, "logo.center").Props["focalX"] = 2.0 }, false},
		{"minimap bad shape", func(p *Profile) { elByID(t, p, "minimapFrame").Props["shape"] = "blob" }, false},
		{"pattern zero spacing", func(p *Profile) {
			p.Elements = append(p.Elements, Element{ID: "pat", Type: TypePattern, Name: "P", Visible: true, Opacity: 1, Anchor: "top-left", X: 0, Y: 0, W: 100, H: 20, Props: map[string]any{"spacing": 0.0}})
		}, false},
		{"pattern negative thickness", func(p *Profile) {
			p.Elements = append(p.Elements, Element{ID: "pat2", Type: TypePattern, Name: "P2", Visible: true, Opacity: 1, Anchor: "top-left", X: 0, Y: 0, W: 100, H: 20, Props: map[string]any{"thickness": -1.0}})
		}, false},
		{"guide out of order", func(p *Profile) { p.Guides[0].X0 = 50; p.Guides[0].X1 = 10 }, false},
		{"guide out of bounds", func(p *Profile) { p.Guides[0].Y1 = 150 }, false},
		{"duplicate guide id", func(p *Profile) { p.Guides[1].ID = p.Guides[0].ID }, false},
		{"protected zone out of bounds", func(p *Profile) { p.Protected[0].X = 9999 }, false},
		{"duplicate protected zone id", func(p *Profile) { p.Protected[1].ID = p.Protected[0].ID }, false},
		{"window must start at x0", func(p *Profile) { elByID(t, p, "window").X = 10 }, false},
		{"window y must match topHeight", func(p *Profile) { p.Frame.TopHeight = 100 }, false},
		{"branding duplicate key", func(p *Profile) { p.Branding[1].Key = p.Branding[0].Key }, false},
		{"branding bad fit", func(p *Profile) { p.Branding[0].Fit = "tile" }, false},
		{"branding bad tone", func(p *Profile) { p.Branding[0].PlateTone = "neon" }, false},
		{"sponsors bad mode", func(p *Profile) { p.Sponsors.Mode = "marquee" }, false},
		{"sponsors zero interval", func(p *Profile) { p.Sponsors.IntervalSec = 0 }, false},
		{"name empty", func(p *Profile) { p.Name = "  " }, false},
		{"unsupported schema", func(p *Profile) { p.SchemaVersion = SchemaVersion + 1 }, false},
		{"bad id", func(p *Profile) { p.ID = "not valid id!" }, false},
		{"wrong canvas", func(p *Profile) { p.Canvas.Width = 1280 }, false},
	}
}

func TestValidateTable(t *testing.T) {
	for _, tc := range validTable(t) {
		t.Run(tc.name, func(t *testing.T) {
			p := DefaultProfile()
			tc.mutate(&p)
			err := Validate(p)
			if tc.ok && err != nil {
				t.Fatalf("expected valid, got %v", err)
			}
			if !tc.ok && !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected ErrInvalid, got %v", err)
			}
		})
	}
}

func TestMigrateLegacyProfiles(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"missing version, canvas, mode, theme", `{"name":"Legacy","elements":[{"id":"window","type":"window","x":0,"y":139,"w":1920,"h":851}]}`},
		{"version zero with partial fields", `{"schemaVersion":0,"id":"old","name":"Old","theme":{"blue":"#111111"},"elements":[{"id":"w","type":"window","w":1920,"h":1080,"opacity":0}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := DecodeProfile([]byte(tc.raw))
			if err != nil {
				t.Fatalf("DecodeProfile: %v", err)
			}
			if p.SchemaVersion != SchemaVersion {
				t.Fatalf("schemaVersion = %d", p.SchemaVersion)
			}
			if p.Canvas.Width != CanvasWidth || p.Canvas.Height != CanvasHeight {
				t.Fatalf("canvas = %+v", p.Canvas)
			}
			if p.Mode != "theme" {
				t.Fatalf("mode = %q", p.Mode)
			}
			for _, k := range ThemeKeys {
				if strings.TrimSpace(p.Theme[k]) == "" {
					t.Errorf("theme.%s not filled", k)
				}
			}
			if p.Elements[0].Opacity != 1 || p.Elements[0].Anchor != "top-left" {
				t.Errorf("element defaults not applied: %+v", p.Elements[0])
			}
			if len(p.Guides) == 0 || len(p.Branding) == 0 {
				t.Errorf("guides/branding not defaulted")
			}
			if p.Sponsors.Mode == "" || p.Sponsors.IntervalSec == 0 {
				t.Errorf("sponsors not defaulted")
			}
			// Migrate is idempotent.
			again := Migrate(p)
			if again.SchemaVersion != p.SchemaVersion || again.Theme["blue"] != p.Theme["blue"] {
				t.Errorf("Migrate not idempotent")
			}
			if err := Validate(again); err != nil {
				t.Errorf("migrated profile invalid: %v", err)
			}
		})
	}
}

func TestDecodeProfileRejectsBadJSONAndFutureSchema(t *testing.T) {
	if _, err := DecodeProfile([]byte("{not json")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad JSON err = %v", err)
	}
	if _, err := DecodeProfile([]byte(`{"id":"future","name":"Future","schemaVersion":99,"canvas":{"width":1920,"height":1080},"mode":"theme","theme":{"blue":"#1","red":"#2","gold":"#3","base":"#4","purple":"#5","silver":"#6"},"elements":[{"id":"w","type":"window","w":10,"h":10}],"sponsors":{"mode":"row","intervalSec":5}}`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("future schema err = %v", err)
	}
}

func TestElementVisibleDefaultsToTrue(t *testing.T) {
	var e Element
	if err := json.Unmarshal([]byte(`{"id":"a","type":"text"}`), &e); err != nil {
		t.Fatal(err)
	}
	if !e.Visible {
		t.Fatal("missing visible should default to true")
	}
	var hidden Element
	if err := json.Unmarshal([]byte(`{"id":"b","type":"text","visible":false}`), &hidden); err != nil {
		t.Fatal(err)
	}
	if hidden.Visible {
		t.Fatal("explicit visible:false must be preserved")
	}
}

func TestCloneIsDeep(t *testing.T) {
	p := DefaultProfile()
	c := p.Clone()
	orig := *elByID(t, &p, "silverLeft")
	cc := elByID(t, &c, "silverLeft")
	cc.Name = "changed"
	cc.Style["fill"] = "pink"
	cc.Props["shape"] = "other"
	c.Theme["blue"] = "#000000"
	c.Guides[0].Name = "changed"
	c.Branding[0].Label = "changed"
	after := *elByID(t, &p, "silverLeft")
	if after.Name == "changed" || after.Style["fill"] == "pink" || after.Props["shape"] == "other" ||
		p.Theme["blue"] == "#000000" || p.Guides[0].Name == "changed" || p.Branding[0].Label == "changed" {
		t.Fatal("Clone shares nested state")
	}
	if orig.Name == "changed" {
		t.Fatal("original mutated")
	}
}

func TestMediaRefs(t *testing.T) {
	p := DefaultProfile()
	if refs := MediaRefs(p); len(refs) != 0 {
		t.Fatalf("default profile should reference no media, got %+v", refs)
	}
	p.Mode = "png"
	p.CustomFrame = "m-frame"
	p.Branding[0].MediaID = "m-season"
	p.Branding[4].MediaID = "m-blue" // blue_logo
	img := Element{ID: "img1", Type: TypeImage, Name: "Sponsor", Visible: true, Props: map[string]any{"mediaId": "m-sponsor"}, Bind: "sponsor_strip"}
	img2 := Element{ID: "img2", Type: TypeImage, Name: "Raw", Visible: true, Bind: "m-raw"}
	img3 := Element{ID: "img3", Type: TypeImage, Name: "Dup", Visible: true, Props: map[string]any{"mediaId": "m-frame"}}
	p.Elements = append(p.Elements, img, img2, img3)
	refs := MediaRefs(p)
	got := map[string]int{}
	for _, r := range refs {
		got[r.MediaID]++
	}
	want := []string{"m-frame", "m-sponsor", "m-raw", "m-season", "m-blue"}
	if len(refs) != len(want) {
		t.Fatalf("refs = %+v", refs)
	}
	for _, id := range want {
		if got[id] != 1 {
			t.Errorf("media %s count = %d", id, got[id])
		}
	}
}

func TestResolveTokens(t *testing.T) {
	data := TokenData{
		Blue: TeamTokens{Name: "UCSM Blue", Code: "UCS", Score: 2},
		Red:  TeamTokens{Name: "Aurora", Code: "AUR", Score: 1},
		Game: 3, BestOf: 5, Stage: "Grand Finals", Tournament: "UCSM", Season: "S2", Date: "2026-12-26",
		Casters: []CasterTokens{{Name: "Mia", Role: "Host"}, {Name: "Kyaw", Role: "Analyst"}},
	}
	cases := []struct {
		tpl  string
		want string
	}{
		{"{blue.name} vs {red.name}", "UCSM Blue vs Aurora"},
		{"{blue.code} {blue.score} - {red.score} {red.code}", "UCS 2 - 1 AUR"},
		{"GAME {game} / BO{bo}", "GAME 3 / BO5"},
		{"{tournament} {season} {stage} {date}", "UCSM S2 Grand Finals 2026-12-26"},
		{"{caster.1.name} ({caster.1.role}), {caster.2.name}", "Mia (Host), Kyaw"},
		{"{caster.3.name}|{caster.0.name}|{caster.x.name}", "||"},
		{"{unknown} {blue.unknown} {red.} {}", "   {}"},
		{"no tokens here", "no tokens here"},
		{"{blue.name", "{blue.name"},
		{"{BLUE.NAME}", ""},
	}
	for _, tc := range cases {
		if got := ResolveTokens(tc.tpl, data); got != tc.want {
			t.Errorf("ResolveTokens(%q) = %q, want %q", tc.tpl, got, tc.want)
		}
	}
}

func TestResolveTokensInjectionStaysLiteral(t *testing.T) {
	evil := `<img src=x onerror=alert(1)><script>alert("x")</script>`
	data := TokenData{Blue: TeamTokens{Name: evil, Code: `"><svg onload=alert(1)>`}}
	got := ResolveTokens("Team: {blue.name}", data)
	if got != "Team: "+evil {
		t.Fatalf("token value was altered: %q", got)
	}
	// Escaping is explicit and idempotent for metadata: the escaped version
	// contains no raw angle brackets and does not double-escape plain text.
	esc := EscapeHTML(got)
	if strings.Contains(esc, "<") || strings.Contains(esc, ">") {
		t.Fatalf("EscapeHTML left markup: %q", esc)
	}
	if !strings.Contains(esc, "&lt;img") || !strings.Contains(esc, "&lt;script&gt;") {
		t.Fatalf("EscapeHTML = %q", esc)
	}
	if strings.Contains(EscapeHTML("a & b"), "&amp;amp;") {
		t.Fatal("double escaping")
	}
	if EscapeHTML(`a & b < c > d " e ' f`) != "a &amp; b &lt; c &gt; d &quot; e &#39; f" {
		t.Fatalf("EscapeHTML basic = %q", EscapeHTML(`a & b < c > d " e ' f`))
	}
	// Braces around markup are not a token; the text passes through verbatim
	// and is only ever rendered with textContent, never as markup.
	if got := ResolveTokens("{<script>}", data); got != "{<script>}" {
		t.Fatalf("brace markup = %q", got)
	}
}

func TestResolveTheme(t *testing.T) {
	theme := map[string]string{"blue": "#1535C8", "red": "#C41F1B"}
	cases := map[string]string{
		"{theme.blue}":             "#1535C8",
		"1px solid {theme.red}":    "1px solid #C41F1B",
		"#{theme.blue}":            "##1535C8",
		"{theme.missing}":          "{theme.missing}",
		"plain #FFFFFF":            "plain #FFFFFF",
		"{theme.blue} {theme.red}": "#1535C8 #C41F1B",
	}
	for in, want := range cases {
		if got := ResolveTheme(in, theme); got != want {
			t.Errorf("ResolveTheme(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBangbooAndMyanmariLineHeightNote(t *testing.T) {
	// The renderer enforces line-height >= 1.5 for Burmese text at runtime;
	// the model only stores lineHeight. This test documents that profiles
	// without a fontSize still validate (the default applies in the renderer).
	p := DefaultProfile()
	el := Element{ID: "t1", Type: TypeText, Name: "Title", Visible: true, Opacity: 1, Anchor: "top-left", W: 400, H: 60,
		Style: map[string]any{"fontFamily": "Noto Sans Myanmar", "lineHeight": 1.6, "text": "မြန်မာ {blue.name}"}}
	p.Elements = append(p.Elements, el)
	if err := Validate(p); err != nil {
		t.Fatalf("Myanmar text element rejected: %v", err)
	}
}
