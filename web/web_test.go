package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// maxOverlayJS is the per-page JavaScript budget (inline scripts plus
// referenced local scripts) for the OBS overlays. The frame overlay is a full
// profile renderer (shapes, gradients, score pips, player heads, casters,
// tokens, view-only camera feeds and managed centre branding), so it has its
// own larger budget; the display overlay's optional frame-trim sync and the
// optional lane-icon loader add a small amount over the original 40 KB budget.
const (
	maxOverlayJS      = 44 * 1024
	maxFrameOverlayJS = 88 * 1024
)

var (
	scriptTagRE  = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script>`)
	scriptSrcRE  = regexp.MustCompile(`\bsrc="([^"]+)"`)
	staticIDRE   = regexp.MustCompile(`\bid="([^"]+)"`)
	dollarIDRE   = regexp.MustCompile(`\$\('([A-Za-z0-9_-]+)'\)`)
	externalURL  = regexp.MustCompile(`(?is)(?:src|href)\s*=\s*["']https?://|url\(\s*["']?https?://|@import\s+(?:url\()?["']?https?://`)
	unsafeDOMAPI = regexp.MustCompile(`\b(?:innerHTML|outerHTML|insertAdjacentHTML)\b|document\.write\s*\(|\beval\s*\(|new\s+Function\s*\(`)
)

func readEmbedded(t *testing.T, name string) string {
	t.Helper()
	raw, err := fs.ReadFile(Site(), name)
	if err != nil {
		t.Fatalf("embedded site is missing %s: %v", name, err)
	}
	if len(raw) == 0 {
		t.Fatalf("embedded file %s is empty", name)
	}
	return string(raw)
}

type scriptScan struct {
	inlineBytes int
	localBytes  int
	refs        []string
	inline      []string
}

// scanScripts walks every <script> tag, collects inline source and resolves
// local src references against the embedded site root.
func scanScripts(t *testing.T, pageName, html string) scriptScan {
	t.Helper()
	var out scriptScan
	for _, m := range scriptTagRE.FindAllStringSubmatch(html, -1) {
		attrs, body := m[1], m[2]
		out.inlineBytes += len(body)
		if strings.TrimSpace(body) != "" {
			out.inline = append(out.inline, body)
		}
		if sm := scriptSrcRE.FindStringSubmatch(attrs); sm != nil {
			src := sm[1]
			out.refs = append(out.refs, src)
			if strings.HasPrefix(src, "/static/") {
				local, err := fs.ReadFile(Site(), "static/"+strings.TrimPrefix(src, "/static/"))
				if err != nil {
					t.Fatalf("%s references missing script %s: %v", pageName, src, err)
				}
				out.localBytes += len(local)
			}
		}
	}
	return out
}

func TestOverlayPagesEmbedded(t *testing.T) {
	for _, name := range []string{
		"index.html",
		"display.html",
		"loading.html",
		"frame.html",
		"static/store.js",
	} {
		if got := readEmbedded(t, name); len(got) == 0 {
			t.Errorf("%s is empty", name)
		}
	}
}

func TestPagesAvoidFaviconRequest(t *testing.T) {
	// A data: favicon keeps browsers from requesting /favicon.ico (which the
	// server intentionally does not serve) and logging a 404 in the console.
	for _, name := range []string{"index.html", "display.html", "loading.html", "frame.html"} {
		src := readEmbedded(t, name)
		if !strings.Contains(src, `<link rel="icon" href="data:,">`) {
			t.Errorf("%s is missing the inline empty favicon link", name)
		}
	}
}

func TestOverlaysHaveNoExternalDependencies(t *testing.T) {
	for _, name := range []string{"display.html", "loading.html", "frame.html", "static/store.js"} {
		src := readEmbedded(t, name)
		// The inline SVG hex background carries the SVG XML namespace; that is
		// an identifier, not a network fetch.
		cleaned := strings.ReplaceAll(src, "http://www.w3.org/2000/svg", "")
		if strings.Contains(cleaned, "http://") || strings.Contains(cleaned, "https://") {
			t.Errorf("%s contains an external http(s) reference", name)
		}
		if externalURL.MatchString(src) {
			t.Errorf("%s loads an external URL via src/href/url()/@import", name)
		}
		if strings.Contains(src, "//cdn") || strings.Contains(src, "cdn.") {
			t.Errorf("%s mentions a CDN", name)
		}
	}
}

func TestOverlayJavaScriptBudget(t *testing.T) {
	budgets := map[string]int{
		"display.html": maxOverlayJS,
		"loading.html": maxOverlayJS,
		"frame.html":   maxFrameOverlayJS,
	}
	for _, name := range []string{"display.html", "loading.html", "frame.html"} {
		src := readEmbedded(t, name)
		scan := scanScripts(t, name, src)
		total := scan.inlineBytes + scan.localBytes
		budget := budgets[name]
		if total > budget {
			t.Errorf("%s ships %d bytes of JavaScript (inline %d + local %d); budget is %d",
				name, total, scan.inlineBytes, scan.localBytes, budget)
		}
		if scan.inlineBytes == 0 {
			t.Errorf("%s has no inline overlay script", name)
		}
	}
	if store := readEmbedded(t, "static/store.js"); len(store) > maxOverlayJS {
		t.Errorf("store.js is %d bytes; budget is %d", len(store), maxOverlayJS)
	}
}

func TestOverlaysDoNotUseUnsafeDOMAPIs(t *testing.T) {
	for _, name := range []string{"display.html", "loading.html", "frame.html", "static/store.js"} {
		src := readEmbedded(t, name)
		// Inline scripts are the only executable part of the HTML pages.
		if name == "static/store.js" {
			if m := unsafeDOMAPI.FindString(src); m != "" {
				t.Errorf("%s uses unsafe DOM API %q", name, m)
			}
			continue
		}
		scan := scanScripts(t, name, src)
		for _, js := range scan.inline {
			if m := unsafeDOMAPI.FindString(js); m != "" {
				t.Errorf("%s inline script uses unsafe DOM API %q", name, m)
			}
		}
	}
}

func TestOverlayScriptsReferenceKnownElements(t *testing.T) {
	for _, name := range []string{"display.html", "loading.html", "frame.html"} {
		src := readEmbedded(t, name)
		ids := make(map[string]bool)
		for _, m := range staticIDRE.FindAllStringSubmatch(src, -1) {
			ids[m[1]] = true
		}
		scan := scanScripts(t, name, src)
		for _, js := range scan.inline {
			for _, m := range dollarIDRE.FindAllStringSubmatch(js, -1) {
				if !ids[m[1]] {
					t.Errorf("%s script looks up #%s but the markup has no such id", name, m[1])
				}
			}
		}
	}
}

func TestDisplayOverlayHooksAndSettings(t *testing.T) {
	src := readEmbedded(t, "display.html")
	scan := scanScripts(t, "display.html", src)
	if len(scan.refs) != 1 || scan.refs[0] != "/static/store.js" {
		t.Fatalf("display.html should load exactly /static/store.js, got %v", scan.refs)
	}

	for _, id := range []string{
		"stage", "hexBg", "brandSub", "timerVal", "otBadge", "timerBar", "timerBarFill",
		"actionLabel", "prepLabel", "pauseMark", "chevBlue", "chevRed", "top",
		"blueName", "redName", "blueLogo", "redLogo", "blueLogoWrap", "redLogoWrap",
		"bluePicks", "redPicks", "blueBans", "redBans",
		"scoreRow", "blueScore", "redScore", "draftOrder", "tournament",
		"tourName", "tourMatch",
	} {
		if !strings.Contains(src, `id="`+id+`"`) {
			t.Errorf("display.html is missing #%s", id)
		}
	}

	for _, want := range []string{
		"DraftKit.Store",
		"DraftKit.cropPosition",
		"objectPosition",
		"+OT",
		"overtime",
		"showPlayerNames",
		"showHeroRoles",
		"showTeamLogos",
		"showScores",
		"showHexBg",
		"showDraftOrder",
		"showTimer",
		"showActionLabel",
		"showTournamentBar",
		"showPauseIndicator",
		"warnAt10",
		"critAt5",
		"setInterval(updateClock, 100)",
		"slotReveal",
		"banReveal",
		// Active-side chevrons (section E) and the swap slide.
		"chevronWave",
		"--chev-shift-mid: 14px",
		"swapBlue",
		"swapRed",
		"chevronTowardCenter",
		"decoding = 'async'",
		"preloadAll",
		"DRAFT STARTS IN",
		"paused",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("display.html is missing expected hook %q", want)
		}
	}
}

// TestOverlayBroadcastSafe enforces section D by construction: the overlay
// pages contain no markup or render code for operator-only elements.
func TestOverlayBroadcastSafe(t *testing.T) {
	operatorIDs := []string{"connPill", "connText", "stepMeta", "phaseLabel", "turnLabel", "turnArrow", "toast"}
	// Operator-only strings: status text, counters and toast UI.
	operatorText := []string{
		"'PAUSED'", `"PAUSED"`, "— PAUSED —", "RECONNECTING", "'LIVE'", `"LIVE"`,
		"'TURN '", `"TURN "`, "'STEP '", `"STEP "`, "showToast", "role=\"status\"", "aria-live",
	}
	for _, name := range []string{"display.html", "loading.html", "frame.html"} {
		src := readEmbedded(t, name)
		scan := scanScripts(t, name, src)
		js := strings.Join(scan.inline, "\n")
		for _, id := range operatorIDs {
			if strings.Contains(src, `id="`+id+`"`) {
				t.Errorf("%s still has an operator-only element #%s", name, id)
			}
		}
		for _, word := range operatorText {
			if strings.Contains(js, word) || strings.Contains(src, word) {
				t.Errorf("%s contains operator text %q", name, word)
			}
		}
	}
	// The display overlay may only show the deliberate pause mark when the
	// "Show pause indicator on stream" toggle is on.
	display := readEmbedded(t, "display.html")
	if !strings.Contains(display, "showPauseIndicator") {
		t.Error("display.html does not honour showPauseIndicator")
	}
}

func TestLoadingOverlayHooks(t *testing.T) {
	src := readEmbedded(t, "loading.html")
	scan := scanScripts(t, "loading.html", src)
	if len(scan.refs) != 1 || scan.refs[0] != "/static/store.js" {
		t.Fatalf("loading.html should load exactly /static/store.js, got %v", scan.refs)
	}

	for _, id := range []string{
		"stage", "hexBg", "blueLogo", "blueLogoWrap", "blueLogoFb", "blueName",
		"blueScoreWrap", "blueScore", "redLogo", "redLogoWrap", "redLogoFb",
		"redName", "redScoreWrap", "redScore", "tourName", "tourMatch",
		"blueCards", "redCards",
	} {
		if !strings.Contains(src, `id="`+id+`"`) {
			t.Errorf("loading.html is missing #%s", id)
		}
	}

	for _, want := range []string{
		"DraftKit.Store",
		"DraftKit.cropPosition",
		"objectPosition",
		"showPlayerNames",
		"showTeamLogos",
		"showScores",
		"showHexBg",
		"spell-badge",
		"player-photo",
		"AWAITING PICK",
		"cardReveal",
		"swapGen",
		"heroPortrait",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("loading.html is missing expected hook %q", want)
		}
	}
}

func TestFrameOverlayHooks(t *testing.T) {
	src := readEmbedded(t, "frame.html")
	scan := scanScripts(t, "frame.html", src)
	if len(scan.refs) != 1 || scan.refs[0] != "/static/store.js" {
		t.Fatalf("frame.html should load exactly /static/store.js, got %v", scan.refs)
	}
	for _, id := range []string{"viewport", "stage", "root"} {
		if !strings.Contains(src, `id="`+id+`"`) {
			t.Errorf("frame.html is missing #%s", id)
		}
	}
	for _, want := range []string{
		"DraftKit.Store",
		"DraftKit.isSafeUrl",
		"/api/frame",
		"testPattern",
		"payload.testPattern",
		"'casters'",
		"'gamePlate'",
		"'teamBlock'",
		"'minimapFrame'",
		"GAME {game}",
		"displayGame",
		"preload",
		"decode",
		"document.fonts",
		"font-display: block",
		"tabular-nums",
		"lh = 1.5",
		"'Noto Sans Myanmar'",
		"'Oxanium'",
		"/fonts/oxanium-latin-700.woff2",
		"/fonts/oxanium-latin-800.woff2",
		"/fonts/noto-sans-myanmar-myanmar-400.woff2",
		"/fonts/noto-sans-myanmar-myanmar-700.woff2",
		"store.on('frame'",
		"refetch",
		"lastRev",
		"lastStateRevision",
		"state.revision !== lastStateRevision",
		"bind === 'logo.center'",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("frame.html is missing expected hook %q", want)
		}
	}
	// The game plate must fall back to GAME 1 when GameNo is 0 (reset state).
	if !strings.Contains(src, "return n < 1 ? 1 : n;") {
		t.Errorf("frame.html must clamp the displayed game number to at least 1")
	}
	// A transparent cutout: the stage/body must not paint an opaque backdrop.
	if strings.Contains(src, "background: #0") || strings.Contains(src, "background: #1") {
		t.Errorf("frame.html must keep the page backdrop transparent")
	}
}

func TestStoreContract(t *testing.T) {
	src := readEmbedded(t, "static/store.js")
	for _, want := range []string{
		"'use strict'",
		"EventSource",
		"/api/events",
		"lastEventId",
		"RECONNECT_MS",
		"es.addEventListener(name",
		"listen('snapshot'",
		"listen('state'",
		"listen('heroes'",
		"listen('spells'",
		"listen('toast'",
		"listen('frame'",
		"self.frame = payload",
		"remainingMs",
		"timerSeconds",
		"timerLive",
		"stepView",
		"heroForSlot",
		"cropPosition",
		"isSafeUrl",
		"DraftKit",
		"Audio",
		"(assets|static|seed|screen-media|media)",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("store.js is missing expected contract piece %q", want)
		}
	}
	if strings.Contains(src, "innerHTML") {
		t.Errorf("store.js must not use innerHTML")
	}
}

// --- Admin control panel ---------------------------------------------------

func TestAdminPageEmbedded(t *testing.T) {
	for _, name := range []string{"index.html", "static/admin.js", "static/admin.css"} {
		if got := readEmbedded(t, name); len(got) == 0 {
			t.Errorf("%s is empty", name)
		}
	}
}

func TestAdminPageScriptOrderAndNoInlineJS(t *testing.T) {
	src := readEmbedded(t, "index.html")
	scan := scanScripts(t, "index.html", src)
	want := []string{"/static/store.js", "/static/admin.js"}
	if len(scan.refs) != len(want) {
		t.Fatalf("index.html should load exactly %v, got %v", want, scan.refs)
	}
	for i := range want {
		if scan.refs[i] != want[i] {
			t.Errorf("index.html script %d = %q, want %q", i, scan.refs[i], want[i])
		}
	}
	if scan.inlineBytes != 0 {
		t.Errorf("index.html should have no inline JavaScript, found %d bytes", scan.inlineBytes)
	}
	if !strings.Contains(src, `href="/static/admin.css"`) {
		t.Errorf("index.html does not link /static/admin.css")
	}
}

func TestAdminAssetsHaveNoExternalDependencies(t *testing.T) {
	for _, name := range []string{"index.html", "static/admin.js", "static/admin.css"} {
		src := readEmbedded(t, name)
		if strings.Contains(src, "http://") || strings.Contains(src, "https://") {
			t.Errorf("%s contains an external http(s) reference", name)
		}
		if externalURL.MatchString(src) {
			t.Errorf("%s loads an external URL via src/href/url()/@import", name)
		}
		if strings.Contains(src, "//cdn") || strings.Contains(src, "cdn.") {
			t.Errorf("%s mentions a CDN", name)
		}
	}

	// The admin page must only pull same-origin scripts/styles.
	for _, name := range []string{"index.html", "static/admin.js", "static/admin.css"} {
		src := readEmbedded(t, name)
		for _, bad := range []string{`src="//`, `href="//`, "url(//", `@import "`} {
			if strings.Contains(src, bad) {
				t.Errorf("%s contains a protocol-relative or remote import (%q)", name, bad)
			}
		}
	}
}

func TestAdminHasVDOCameraPreviewControls(t *testing.T) {
	src := readEmbedded(t, "index.html")
	for _, id := range []string{"cameraPreviewAspect", "cameraPreviewMirror", "btnCameraPreview", "btnCameraOpenViewer", "cameraFeedPreview"} {
		if !strings.Contains(src, `id="`+id+`"`) {
			t.Errorf("index.html is missing camera preview control %q", id)
		}
	}
	if !strings.Contains(src, `id="btnCameraOpenViewer" href="#" target="_blank"`) ||
		!strings.Contains(src, `rel="noopener noreferrer"`) {
		t.Error("camera viewer fallback must open a new tab without giving it access to the opener")
	}
	for _, id := range []string{"cameraPreviewAspect", "cameraStyleAspect", "cameraFitAspect"} {
		idAt := strings.Index(src, `id="`+id+`"`)
		if idAt < 0 {
			t.Errorf("index.html is missing camera aspect control %q", id)
			continue
		}
		selectAt := strings.LastIndex(src[:idAt], "<select")
		selectEnd := strings.Index(src[idAt:], "</select>")
		if selectAt < 0 || selectEnd < 0 ||
			!strings.Contains(src[selectAt:idAt+selectEnd], `<option value="16:9" selected>16:9</option>`) {
			t.Errorf("%s should default to 16:9", id)
		}
	}
	css := readEmbedded(t, "static/admin.css")
	for _, want := range []string{"max-width: 720px", "aspect-ratio: 16 / 9", "border: 3px solid var(--gold)"} {
		if !strings.Contains(css, want) {
			t.Errorf("camera preview style is missing %q", want)
		}
	}
}

func TestAdminScriptDoesNotUseUnsafeDOMAPIs(t *testing.T) {
	js := readEmbedded(t, "static/admin.js")
	if m := unsafeDOMAPI.FindString(js); m != "" {
		t.Errorf("admin.js uses unsafe DOM API %q", m)
	}
	if strings.Contains(js, "document.cookie") {
		t.Errorf("admin.js must not read or write document.cookie")
	}
	src := readEmbedded(t, "index.html")
	scan := scanScripts(t, "index.html", src)
	for _, inline := range scan.inline {
		if m := unsafeDOMAPI.FindString(inline); m != "" {
			t.Errorf("index.html inline script uses unsafe DOM API %q", m)
		}
	}
}

func TestAdminPageRequiredElements(t *testing.T) {
	src := readEmbedded(t, "index.html")
	required := []string{
		// Top bar and navigation
		"sessionChip", "sessionBadge", "sessionTimer", "sessionTurn", "connPill", "connText", "btnLogout",
		// Sections
		"sec-draft", "sec-timer", "sec-order", "sec-blue", "sec-red", "sec-heroes", "sec-spells",
		"sec-tournament", "sec-display", "sec-data",
		// Draft control
		"dcStatusBadge", "dcStatusText", "dcTimer", "dcPhase", "dcTurn", "dcStepMeta",
		"btnStart", "btnPause", "btnResume", "btnSkipSlot", "btnSkipTurn", "btnUndo", "btnReset",
		"orderSummary", "phaseSteps", "swapArea", "swapHint", "swapBlue", "swapRed", "btnFinishSwap",
		"draftBoard", "quickCount", "quickContext", "quickSearch", "quickRoleChips",
		"quickSort", "quickHeroGrid",
		// Timer & rules
		"settingsDirty", "setBanTimer", "setPickTimer", "setSwapTimer", "setPrepTimer", "setOvertimeTimer",
		"setAutoAdvance", "setSoundAlerts", "setWarnAt10", "setCritAt5", "setOnTimeout",
		"btnSaveSettings", "btnResetSettings",
		// Order editor
		"seqDirtyPill", "presetRanked", "presetTournament", "presetLegacy", "orderLockedHint",
		"seqCountText", "seqEditor", "seqAddBar", "btnSaveOrder", "btnResetOrder",
		// Teams
		"blueTeamDirty", "redTeamDirty", "blueLogoBox", "redLogoBox", "blueLogoImg", "redLogoImg",
		"blueLogoFb", "redLogoFb", "blueLogoFile", "redLogoFile", "blueLogoUpload", "redLogoUpload",
		"blueLogoRemove", "redLogoRemove", "blueName", "redName", "blueCode", "redCode",
		"blueScore", "redScore", "bluePlayers", "redPlayers",
		"btnSaveTeamBlue", "btnSaveTeamRed", "btnResetTeamBlue", "btnResetTeamRed",
		// Catalogs
		"btnAddHero", "poolSearch", "poolRoleChips", "poolSort", "poolCount", "heroPoolGrid",
		"btnAddSpell", "spellCount", "spellList",
		// Tournament & display
		"tourDirty", "tourName", "tourStage", "tourMatch", "tourBestOf", "tourDate", "tourGameNo",
		"btnSaveTournament", "btnResetTournament",
		"btnResetSeries", "nextGameHint",
		"dispShowPlayerNames", "dispShowHeroRoles", "dispShowTeamLogos", "dispShowScores",
		"dispShowHexBg", "dispShowDraftOrder", "displayUrl", "loadingUrl", "frameUrl",
		"btnCopyDisplay", "btnCopyLoading", "btnCopyFrame",
		"btnOpenDisplay", "btnOpenLoading", "btnOpenFrame",
		// Data & backup
		"dataRevText", "dataSessionText", "dataHeroCount", "dataSpellCount",
		"btnBackup", "restoreFile", "btnRestore",
		// Hero modal
		"heroModal", "heroModalTitle", "heroModalClose", "heroPreviewImg", "heroPreviewFb",
		"heroCropX", "heroCropXVal", "heroCropY", "heroCropYVal", "heroFile", "heroImageUrl",
		"heroImageHint", "heroName", "heroRole", "heroRole2", "heroTier", "heroLanes",
		"heroFormError", "heroSaveBtn", "heroCancelBtn",
		// Spell modal
		"spellModal", "spellModalTitle", "spellModalClose", "spellPreviewImg", "spellPreviewFb",
		"spellName", "spellFile", "spellImageUrl", "spellFileHint", "spellFormError",
		"spellSaveBtn", "spellCancelBtn",
		// Lock confirm dialog, generic confirm dialog and toasts
		"lockModal", "lockTitle", "lockLive", "lockClock", "lockPortrait", "lockHeroName", "lockRoles",
		"lockHeroSearch", "lockHeroList", "lockPlayer", "lockPlayerCard", "lockPlayerPhoto",
		"lockPlayerName", "lockPlayerRole", "lockOrder", "lockSpells", "lockError",
		"lockCancelBtn", "lockConfirmBtn",
		"confirmModal", "confirmTitle", "confirmMessage", "confirmOkBtn", "confirmCancelBtn",
		"confirmClose", "toasts",
	}
	for _, id := range required {
		if !strings.Contains(src, `id="`+id+`"`) {
			t.Errorf("index.html is missing #%s", id)
		}
	}
	for _, setting := range []string{
		"showPlayerNames", "showHeroRoles", "showTeamLogos", "showScores", "showHexBg", "showDraftOrder",
	} {
		if !strings.Contains(src, `data-display-setting="`+setting+`"`) {
			t.Errorf("index.html is missing data-display-setting=%q", setting)
		}
	}
	for _, add := range []string{"blue-ban", "red-ban", "blue-pick", "red-pick", "swap"} {
		if !strings.Contains(src, `data-add="`+add+`"`) {
			t.Errorf("index.html is missing order add button %q", add)
		}
	}
}

func TestAdminScriptLooksUpExistingElements(t *testing.T) {
	src := readEmbedded(t, "index.html")
	ids := make(map[string]bool)
	for _, m := range staticIDRE.FindAllStringSubmatch(src, -1) {
		ids[m[1]] = true
	}
	js := readEmbedded(t, "static/admin.js")
	if strings.Contains(js, `$("`) {
		t.Errorf("admin.js should use single-quoted element ids for testability")
	}
	for _, m := range dollarIDRE.FindAllStringSubmatch(js, -1) {
		if !ids[m[1]] {
			t.Errorf("admin.js looks up #%s but index.html has no such id", m[1])
		}
	}
}

func TestAdminScriptHooksAndEndpoints(t *testing.T) {
	js := readEmbedded(t, "static/admin.js")
	for _, want := range []string{
		"DraftKit.Store",
		"DraftKit.cropPosition",
		"DraftKit.clockText",
		"DraftKit.isSafeUrl",
		"new DraftKit.Store()",
		"objectPosition",
		"/api/draft/start",
		"/api/draft/pause",
		"/api/draft/resume",
		"/api/draft/skip-slot",
		"/api/draft/skip-turn",
		"/api/draft/undo",
		"/api/draft/reset",
		"/api/draft/finish-swap",
		"/api/draft/lock",
		"/api/draft/swap",
		"/api/sequence",
		"/api/sequence/preset/",
		"/api/settings",
		"/api/tournament",
		"/api/teams/",
		"/api/series/reset",
		"/frame",
		"seriesDecided",
		"displayGameNo",
		"nextGameOutcome",
		"/players/",
		"/logo",
		"/photo",
		"/api/heroes",
		"/api/spells",
		"/api/spells/order",
		"/api/backup",
		"/api/restore",
		"/api/logout",
		"/login",
		"credentials: 'same-origin'",
		"createElement",
		"textContent",
		"'Escape'",
		"heroSortOrder",
		"fitText",
		"sequenceCounts",
		"NOT_A_PICK_STEP",
		"expectedStep",
		"heroId",
		"playerIndex",
		"spellId",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("admin.js is missing expected hook %q", want)
		}
	}
	// Upload endpoints must be sent as FormData.
	if !strings.Contains(js, "new FormData()") {
		t.Errorf("admin.js must use FormData for uploads")
	}
	if !strings.Contains(js, "navigator.clipboard") {
		t.Errorf("admin.js should support copying overlay URLs")
	}
	if !strings.Contains(js, "URL.createObjectURL") {
		t.Errorf("admin.js should support previews and backup downloads")
	}
}

func TestAdminCSSHidesHiddenAndSupportsTheme(t *testing.T) {
	css := readEmbedded(t, "static/admin.css")
	for _, want := range []string{
		"[hidden]",
		"display: none !important",
		".side-item.active",
		".section.active",
		".hero-tile",
		".swap-thumb",
		".board-thumb",
		".toast-item",
		".modal-overlay",
		"@media",
		"@font-face",
		"'Chakra Petch'",
		"'Orbitron'",
		"/fonts/chakra-petch-latin-500.woff2",
		"/fonts/orbitron-latin-900.woff2",
		"tabular-nums",
		".board-slot.next",
		".hero-grid.locked",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("admin.css is missing expected rule %q", want)
		}
	}
	if strings.Contains(css, "https://") || strings.Contains(css, "http://") {
		t.Errorf("admin.css must use self-hosted fonts only")
	}
	if strings.Contains(css, ".context-line.manual") {
		t.Errorf("admin.css still styles the removed manual override banner")
	}
}

// TestManualOverrideRemoved guards against any manual override UI or API
// wiring creeping back into the admin panel.
func TestManualOverrideRemoved(t *testing.T) {
	for _, name := range []string{"index.html", "static/admin.js", "static/admin.css"} {
		src := readEmbedded(t, name)
		for _, bad := range []string{"manualModes", "/api/draft/manual", "Manual override", "manualMode", "data-mode="} {
			if strings.Contains(src, bad) {
				t.Errorf("%s still contains manual override remnant %q", name, bad)
			}
		}
	}
}

func TestOverlaysPreloadSelfHostedFonts(t *testing.T) {
	for _, name := range []string{"display.html", "loading.html", "frame.html", "index.html"} {
		src := readEmbedded(t, name)
		for _, want := range []string{
			`rel="preload"`,
			`href="/fonts/chakra-petch-latin-700.woff2"`,
			`href="/fonts/orbitron-latin-900.woff2"`,
			`type="font/woff2"`,
		} {
			if !strings.Contains(src, want) {
				t.Errorf("%s is missing font preload piece %q", name, want)
			}
		}
	}
}

func TestOverlaysUseSelfHostedFontFaces(t *testing.T) {
	for _, name := range []string{"display.html", "loading.html"} {
		src := readEmbedded(t, name)
		for _, want := range []string{
			"@font-face",
			"'Chakra Petch'",
			"'Orbitron'",
			"font-display: block",
			"/fonts/chakra-petch-latin-600.woff2",
			"/fonts/chakra-petch-thai-700.woff2",
			"/fonts/orbitron-latin-700.woff2",
			"/fonts/orbitron-latin-900.woff2",
			"font-variant-numeric: tabular-nums",
			"fitText",
		} {
			if !strings.Contains(src, want) {
				t.Errorf("%s is missing expected font/overlay hook %q", name, want)
			}
		}
	}
	// The display overlay owns the countdown; its type scale is variable-driven.
	for _, want := range []string{"--fs-timer", "220px", "8px", "460px 150px 1fr 150px 460px"} {
		if !strings.Contains(readEmbedded(t, "display.html"), want) {
			t.Errorf("display.html is missing expected overlay size hook %q", want)
		}
	}
	// The loading overlay uses its own size variables.
	for _, want := range []string{"--fs-player", "--fs-hero", "--fs-spell", "--card-w", "card-hero-name"} {
		if !strings.Contains(readEmbedded(t, "loading.html"), want) {
			t.Errorf("loading.html is missing expected overlay size hook %q", want)
		}
	}
}

func TestEmbeddedFontsPresent(t *testing.T) {
	for _, name := range []string{
		"chakra-petch-latin-500.woff2",
		"chakra-petch-latin-600.woff2",
		"chakra-petch-latin-700.woff2",
		"chakra-petch-thai-500.woff2",
		"chakra-petch-thai-600.woff2",
		"chakra-petch-thai-700.woff2",
		"orbitron-latin-700.woff2",
		"orbitron-latin-900.woff2",
		"oxanium-latin-700.woff2",
		"oxanium-latin-800.woff2",
		"noto-sans-myanmar-myanmar-400.woff2",
		"noto-sans-myanmar-myanmar-700.woff2",
		"LICENSE.txt",
	} {
		raw, err := fs.ReadFile(Fonts(), name)
		if err != nil {
			t.Fatalf("embedded font missing %s: %v", name, err)
		}
		if len(raw) < 4 {
			t.Fatalf("embedded font %s is empty", name)
		}
		if strings.HasSuffix(name, ".woff2") && string(raw[:4]) != "wOF2" {
			t.Errorf("%s is not a WOFF2 file (magic %q)", name, raw[:4])
		}
	}
}

// --- Sixth follow-up: /control page + new admin hooks ----------------------

func TestControlPageSelfHostedAndSafe(t *testing.T) {
	for _, name := range []string{"control.html", "static/control.js", "static/admin.css"} {
		if got := readEmbedded(t, name); len(got) == 0 {
			t.Errorf("%s is empty", name)
		}
	}
	src := readEmbedded(t, "control.html")
	for _, want := range []string{
		`<link rel="icon" href="data:,">`,
		`href="/static/admin.css"`,
		`rel="preload"`,
		`href="/fonts/chakra-petch-latin-700.woff2"`,
		`href="/fonts/orbitron-latin-900.woff2"`,
		`id="ctlHeadsBlue"`,
		`id="ctlHeadsRed"`,
		`id="ctlHeadsBoth"`,
		`id="ctlLineupRows"`,
		`id="ctlLineupMode"`,
		`id="ctlLineupApply"`,
		`<option value="custom">Custom drag</option>`,
		`PREVIEW VS IN-GAME`,
		`id="ctlScrStarting"`,
		`id="ctlScrBreak"`,
		`id="ctlScrNext"`,
		`id="ctlScrEnding"`,
		`id="ctlScrStatus"`,
		`id="ctlScrDuration"`,
		`id="ctlScrSetDuration"`,
		`href="/screen"`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("control.html is missing %q", want)
		}
	}
	scan := scanScripts(t, "control.html", src)
	wantScripts := []string{"/static/store.js", "/static/control.js"}
	if len(scan.refs) != len(wantScripts) {
		t.Fatalf("control.html scripts = %v, want %v", scan.refs, wantScripts)
	}
	for i := range wantScripts {
		if scan.refs[i] != wantScripts[i] {
			t.Errorf("control.html script %d = %q, want %q", i, scan.refs[i], wantScripts[i])
		}
	}
	controlJS := readEmbedded(t, "static/control.js")
	for _, want := range []string{"Move player up", "Move player down", "moveLineupRow", "expectedRev: Number(store.state.revision)"} {
		if !strings.Contains(controlJS, want) {
			t.Errorf("control.js is missing lineup reorder hook %q", want)
		}
	}
	if scan.inlineBytes != 0 {
		t.Errorf("control.html should have no inline JavaScript, found %d bytes", scan.inlineBytes)
	}
	for _, name := range []string{"control.html", "static/control.js"} {
		body := readEmbedded(t, name)
		cleaned := strings.ReplaceAll(body, "http://www.w3.org/2000/svg", "")
		if strings.Contains(cleaned, "http://") || strings.Contains(cleaned, "https://") {
			t.Errorf("%s contains an external http(s) reference", name)
		}
		if externalURL.MatchString(body) {
			t.Errorf("%s loads an external URL", name)
		}
		if strings.Contains(body, "//cdn") || strings.Contains(body, "cdn.") {
			t.Errorf("%s mentions a CDN", name)
		}
	}
	js := readEmbedded(t, "static/control.js")
	if m := unsafeDOMAPI.FindString(js); m != "" {
		t.Errorf("control.js uses unsafe DOM API %q", m)
	}
	ids := make(map[string]bool)
	for _, m := range staticIDRE.FindAllStringSubmatch(src, -1) {
		ids[m[1]] = true
	}
	if strings.Contains(js, `$("`) {
		t.Errorf("control.js should use single-quoted element ids")
	}
	for _, m := range dollarIDRE.FindAllStringSubmatch(js, -1) {
		if !ids[m[1]] {
			t.Errorf("control.js looks up #%s but control.html has no such id", m[1])
		}
	}
	for _, want := range []string{
		"/api/frame/heads", "/api/frame/heads/toggle", "/api/lineup/", "/by-heroes",
		"/copy-previous", "/api/settings", "HIDDEN ON AIR", "mlbb-draft.hotkeys", "Alt+1", "Alt+H",
		"/api/screen/mode", "/api/screen/countdown/set", "/api/screen/countdown/add", "/api/screen/presets/",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("control.js is missing expected hook %q", want)
		}
	}
}

func TestAdminFollowUpHooks(t *testing.T) {
	js := readEmbedded(t, "static/admin.js")
	for _, want := range []string{
		"resetQuickAfterLock", "quickSearchClear", "/api/frame/heads", "/api/frame/heads/toggle",
		"/api/lineup/", "/by-heroes", "/copy-previous", "/api/heroes/portraits/fetch",
		"/api/jobs/", "/api/frame/contrast-report", "fitCoverToTargets", "COVER_INCOMPLETE",
		"HIDDEN ON AIR", "frame-heads", "icon-fallback", "portraitMissing", "lineupKeepOrder",
		"lineupHeroBadge", "setKeepLineupOrder", "setAutoHideHeadsSec", "setShowHeroBadge",
		"Move player up", "Move player down", "expectedRev: Number(store.state.revision)",
		"uploadRoleIcon", "api('POST', '/api/media'", "role-icon",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("admin.js is missing sixth-follow-up hook %q", want)
		}
	}
	html := readEmbedded(t, "index.html")
	for _, want := range []string{
		`id="quickSearchClear"`, `id="setKeepLineupOrder"`, `id="setResetRoleChipAfterLock"`,
		`id="setShowHeroBadge"`, `id="setHeadsDefaultVisible"`, `id="setAutoShowHeads"`,
		`id="setAutoHideHeadsSec"`, `id="portraitPanel"`, `id="btnPortraitFetchMissing"`,
		`id="btnPortraitFetchAll"`, `id="btnPortraitFetchSelected"`, `id="frameContrastCard"`,
		`id="frameCoverCard"`, `id="btnFrameFixContrast"`, `id="btnFrameFitCover"`,
		`id="btnFrameApplyCover"`, `id="frameLineupCard"`, `id="btnHeadsBlue"`, `id="btnHeadsRed"`,
		`id="btnHeadsBoth"`, `id="hkBlue"`, `id="btnSaveHotkeys"`, `id="lineupPreview"`,
		`id="lineupRows"`, `<option value="custom">Custom drag</option>`, `id="heroAvatarImg"`, `href="/control"`,
		"replacement file on an individual role row",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html is missing sixth-follow-up element %q", want)
		}
	}
}
