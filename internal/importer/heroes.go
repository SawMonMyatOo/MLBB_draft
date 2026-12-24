package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mlbb-draft/internal/assets"
	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/netfetch"
	"mlbb-draft/internal/store"
	"mlbb-draft/seed"
)

// OfficialHeroAPIURL is the public hero list endpoint used by the official
// Mobile Legends site. It returns the hero name, portrait URL, class tags and
// lane tags for every hero.
const OfficialHeroAPIURL = "https://api.gms.moontontech.com/api/gms/source/2669606/2756564"

const (
	heroImageMaxDim   = 512
	maxHeroSourceSize = 64 << 20 // 64 MiB is plenty for the full roster JSON
)

// officialHeroRequestBody asks the GMS endpoint for just the hero fields the
// importer needs, matching the payload the legacy import script used.
const officialHeroRequestBody = `{"pageSize":200,"pageIndex":1,"filters":[],"sorts":[{"data":{"field":"hero_id","order":"desc"},"type":"sequence"}],"fields":["id","hero_id","hero.data.name","hero.data.smallmap","hero.data.sortid","hero.data.roadsort"],"object":[]}`

// HeroImportOptions controls ImportHeroes. Zero values are ready to use
// except DataDir, which defaults to ./data.
type HeroImportOptions struct {
	// DataDir is the server data directory containing heroes.json and
	// assets/. It is created and seeded on first use, like store.Open.
	DataDir string
	// Source is a local JSON file, an http(s) URL, "-" for stdin, or empty
	// to query the official hero API. Accepted shapes: the official GMS
	// response, a plain JSON array of heroes, or {"heroes":[...]}.
	Source string
	// OfficialURL overrides the endpoint used when Source is empty (tests).
	OfficialURL string
	// FetchImages downloads/stores portraits for new heroes and for heroes
	// that do not have a local /assets/ image yet.
	FetchImages bool
	// RefreshImages also replaces images that are already stored locally.
	RefreshImages bool
	// Prune removes catalog heroes that do not appear in the source.
	Prune bool
	// DryRun reports what would change without writing files or downloading
	// images.
	DryRun bool
	// MaxImageBytes caps downloaded portraits (default 5 MiB).
	MaxImageBytes int64
	// HTTPClient is used for the hero list request (default 60s timeout).
	HTTPClient *http.Client
	// AllowPlainHTTP reaches an approved plain-HTTP source (tests only).
	AllowPlainHTTP bool
	// Logf receives progress lines (optional).
	Logf func(format string, args ...any)
}

// HeroImportSummary reports what ImportHeroes did (or would do on a dry run).
type HeroImportSummary struct {
	Source       string
	Added        int
	Updated      int
	Unchanged    int
	Removed      int
	ImagesStored int
	ImagesFailed int
	Warnings     []string
	Total        int
	DryRun       bool
	Changed      bool
	addedNames   []string
	updatedNames []string
	removedNames []string
}

func (s *HeroImportSummary) warnf(format string, args ...any) {
	if len(s.Warnings) < 50 {
		s.Warnings = append(s.Warnings, fmt.Sprintf(format, args...))
	}
}

// importCandidate is one hero normalized from any supported source format.
type importCandidate struct {
	Name     string
	Role     string
	Role2    string
	Tier     string
	Lanes    []string
	CropX    float64
	CropY    float64
	ImageRef string

	hasRole  bool
	hasRole2 bool
	hasTier  bool
	hasLanes bool
	hasCropX bool
	hasCropY bool

	// overwriteExisting is true for hand-authored hero lists: their explicit
	// fields replace catalog values. Official API metadata only fills gaps so
	// curated event roles, tiers and crop focus survive re-imports.
	overwriteExisting bool
}

// sourceHero is the plain-list hero format accepted from files and URLs.
type sourceHero struct {
	Name     string          `json:"name"`
	Role     string          `json:"role"`
	Role2    string          `json:"role2"`
	Tier     string          `json:"tier"`
	Lanes    json.RawMessage `json:"lanes"`
	Img      string          `json:"img"`
	ImgURL   string          `json:"imgUrl"`
	ImageURL string          `json:"imageUrl"`
	CropX    *float64        `json:"cropX"`
	CropY    *float64        `json:"cropY"`
}

type officialTag struct {
	Data struct {
		SortTitle string `json:"sort_title"`
		RoadTitle string `json:"road_sort_title"`
	} `json:"data"`
	Caption string `json:"caption"`
}

type officialEnvelope struct {
	Data *struct {
		Records []struct {
			Data struct {
				Hero struct {
					Data struct {
						Name     string            `json:"name"`
						SmallMap string            `json:"smallmap"`
						SortID   []json.RawMessage `json:"sortid"`
						RoadSort []json.RawMessage `json:"roadsort"`
					} `json:"data"`
				} `json:"hero"`
			} `json:"data"`
		} `json:"records"`
	} `json:"data"`
}

// ImportHeroes merges a hero roster source into DATA_DIR/heroes.json. New
// heroes get IDs above the current maximum, matching the admin API. Images
// from the source are downloaded once and stored content-addressed so the app
// never hotlinks. The server must not be running against DataDir while this
// runs, because it keeps its own in-memory catalog.
func ImportHeroes(ctx context.Context, opts HeroImportOptions) (*HeroImportSummary, error) {
	if opts.DataDir == "" {
		opts.DataDir = "./data"
	}
	if opts.OfficialURL == "" {
		opts.OfficialURL = OfficialHeroAPIURL
	}
	if opts.MaxImageBytes <= 0 {
		opts.MaxImageBytes = assets.DefaultMaxBytes
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	logf := opts.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}

	sum := &HeroImportSummary{DryRun: opts.DryRun}
	raw, official, baseDir, label, err := readHeroSource(ctx, client, opts)
	if err != nil {
		return nil, err
	}
	sum.Source = label
	logf("reading hero roster from %s", label)
	candidates, err := parseHeroCandidates(raw, official, sum)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("%s: no heroes found in source", label)
	}

	var catalog []draft.Hero
	var st *store.Store
	if opts.DryRun {
		catalog, err = readCatalogHeroes(filepath.Join(opts.DataDir, "heroes.json"))
		if err != nil {
			return nil, err
		}
	} else {
		st, err = store.Open(opts.DataDir)
		if err != nil {
			return nil, err
		}
		defer st.Close()
		catalog, err = st.LoadHeroes()
		if err != nil {
			return nil, err
		}
	}
	if catalog == nil {
		catalog = []draft.Hero{}
	}

	// Keep existing ordering while indexing by case-insensitive name.
	index := make(map[string]int, len(catalog))
	maxID := 0
	for i := range catalog {
		h := &catalog[i]
		h.Name = strings.TrimSpace(h.Name)
		if _, dup := index[strings.ToLower(h.Name)]; !dup {
			index[strings.ToLower(h.Name)] = i
		}
		if h.ID > maxID {
			maxID = h.ID
		}
	}

	var assetsStore *assets.Store
	if !opts.DryRun {
		assetsStore = assets.New(st.AssetsDir(), opts.MaxImageBytes)
	} else {
		assetsStore = assets.New(filepath.Join(opts.DataDir, "assets"), opts.MaxImageBytes)
	}
	// Image downloads run through the shared hygiene client (HTTPS, SSRF
	// checks, size cap, retries); the caller's client keeps its timeout.
	assetsStore.WithDownloader(netfetch.New(netfetch.Options{
		MaxBytes: opts.MaxImageBytes,
		Timeout:  client.Timeout,
	}))
	if opts.AllowPlainHTTP {
		assetsStore.WithDownloader(netfetch.New(netfetch.Options{
			MaxBytes:     opts.MaxImageBytes,
			Timeout:      client.Timeout,
			AllowPrivate: true,
		})).WithPlainHTTPAllowed()
	}

	seenIDs := make(map[int]bool, len(catalog))
	seenNames := make(map[string]bool, len(candidates))
	changed := false
	nextID := maxID

	for _, c := range candidates {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			sum.warnf("skipped a hero without a name")
			continue
		}
		key := strings.ToLower(name)
		if seenNames[key] {
			sum.warnf("duplicate hero %q in source ignored", name)
			continue
		}
		seenNames[key] = true

		if pos, ok := index[key]; ok {
			h := &catalog[pos]
			seenIDs[h.ID] = true
			updated, imgChange, err := mergeExistingHero(h, c, opts, ctx, assetsStore, baseDir, sum, logf)
			if err != nil {
				return nil, err
			}
			switch {
			case updated || imgChange:
				changed = true
				sum.Updated++
				sum.updatedNames = append(sum.updatedNames, h.Name)
				logf("updated %s", h.Name)
			default:
				sum.Unchanged++
			}
			continue
		}

		nextID++
		h := newHeroFromCandidate(nextID, name, c)
		if c.ImageRef != "" && opts.FetchImages {
			if opts.DryRun {
				sum.warnf("dry run: portrait for %s would be fetched", name)
			} else {
				url, imgErr := resolveImageRef(ctx, assetsStore, baseDir, c.ImageRef)
				if imgErr != nil {
					sum.ImagesFailed++
					sum.warnf("hero %s: portrait not imported: %v", name, imgErr)
				} else if url != "" {
					h.Img = url
					sum.ImagesStored++
					logf("stored portrait for %s -> %s", name, url)
				}
			}
		}
		catalog = append(catalog, h)
		changed = true
		sum.Added++
		sum.addedNames = append(sum.addedNames, name)
		logf("added %s (#%d)", name, h.ID)
	}

	if opts.Prune {
		kept := make([]draft.Hero, 0, len(catalog))
		for _, h := range catalog {
			// Heroes added above are never marked in seenIDs unless they came
			// from the existing catalog, so check by name as well.
			if seenIDs[h.ID] || seenNames[strings.ToLower(h.Name)] {
				kept = append(kept, h)
				continue
			}
			sum.Removed++
			sum.removedNames = append(sum.removedNames, h.Name)
			changed = true
			logf("removed %s", h.Name)
		}
		catalog = kept
	}
	sum.Total = len(catalog)
	sum.Changed = changed

	if opts.DryRun {
		return sum, nil
	}
	if changed {
		if err := st.SaveHeroes(catalog); err != nil {
			return nil, fmt.Errorf("save heroes: %w", err)
		}
	}
	return sum, nil
}

// mergeExistingHero applies a candidate to a hero already in the catalog and
// reports whether metadata or the image changed.
func mergeExistingHero(h *draft.Hero, c importCandidate, opts HeroImportOptions, ctx context.Context, assetsStore *assets.Store, baseDir string, sum *HeroImportSummary, logf func(string, ...any)) (updated, imgChanged bool, err error) {
	before := *h
	before.Lanes = append([]string(nil), h.Lanes...)

	roleValid := canonicalRole(h.Role) != ""
	if !roleValid {
		h.Role = ""
	}
	if c.hasRole && c.overwriteExisting && c.Role != "" && c.Role != h.Role {
		h.Role = c.Role
	}
	if h.Role == "" {
		h.Role = "Fighter"
	}
	if h.Role2 != "" && (canonicalRole(h.Role2) == "" || canonicalRole(h.Role2) == h.Role) {
		h.Role2 = ""
	}
	if c.hasRole2 && c.overwriteExisting {
		h.Role2 = c.Role2
	}
	if h.Role2 == h.Role {
		h.Role2 = ""
	}
	if canonicalTier(h.Tier) == "" {
		h.Tier = "C"
	}
	if c.hasTier && c.overwriteExisting && c.Tier != "" {
		h.Tier = c.Tier
	}
	if len(h.Lanes) == 0 && len(c.Lanes) > 0 {
		h.Lanes = append([]string(nil), c.Lanes...)
	} else if c.hasLanes && c.overwriteExisting {
		h.Lanes = append([]string(nil), c.Lanes...)
	} else {
		h.Lanes = normalizeLanes(h.Lanes)
	}
	if c.hasCropX && c.overwriteExisting {
		h.CropX = clampCrop(c.CropX)
	}
	if c.hasCropY && c.overwriteExisting {
		h.CropY = clampCrop(c.CropY)
	}

	updated = !sameHeroMeta(before, *h)

	// Portraits: fill missing/non-local images, or refresh when asked.
	needImage := opts.FetchImages && c.ImageRef != "" &&
		(h.Img == "" || !strings.HasPrefix(h.Img, "/assets/") || opts.RefreshImages)
	if needImage {
		if opts.DryRun {
			sum.warnf("dry run: portrait for %s would be fetched", h.Name)
			if h.Img == "" || !strings.HasPrefix(h.Img, "/assets/") {
				// Count as a pending change so a dry run reports an update.
				updated = true
			}
		} else {
			url, imgErr := resolveImageRef(ctx, assetsStore, baseDir, c.ImageRef)
			if imgErr != nil {
				sum.ImagesFailed++
				sum.warnf("hero %s: portrait not imported: %v", h.Name, imgErr)
			} else if url != "" && url != h.Img {
				h.Img = url
				imgChanged = true
				sum.ImagesStored++
				logf("stored portrait for %s -> %s", h.Name, url)
			}
		}
	}
	if !updated && !imgChanged {
		*h = before
	}
	return updated || imgChanged, imgChanged, nil
}

func sameHeroMeta(a, b draft.Hero) bool {
	if a.Role != b.Role || a.Role2 != b.Role2 || a.Tier != b.Tier || a.Img != b.Img ||
		a.CropX != b.CropX || a.CropY != b.CropY || len(a.Lanes) != len(b.Lanes) {
		return false
	}
	for i := range a.Lanes {
		if a.Lanes[i] != b.Lanes[i] {
			return false
		}
	}
	return true
}

func newHeroFromCandidate(id int, name string, c importCandidate) draft.Hero {
	h := draft.Hero{
		ID:    id,
		Name:  name,
		Role:  "Fighter",
		Tier:  "C",
		CropX: 50,
		CropY: 50,
	}
	if c.hasRole && c.Role != "" {
		h.Role = c.Role
	}
	if c.hasRole2 && c.Role2 != "" && c.Role2 != h.Role {
		h.Role2 = c.Role2
	}
	if c.hasTier && c.Tier != "" {
		h.Tier = c.Tier
	}
	if c.hasLanes {
		h.Lanes = append([]string(nil), c.Lanes...)
	}
	if c.hasCropX {
		h.CropX = clampCrop(c.CropX)
	}
	if c.hasCropY {
		h.CropY = clampCrop(c.CropY)
	}
	return h
}

// readCatalogHeroes loads heroes.json without creating or seeding anything so
// dry runs stay read-only. A missing file means a fresh install: seed catalog.
func readCatalogHeroes(path string) ([]draft.Hero, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return seed.Heroes(), nil
	}
	if err != nil {
		return nil, fmt.Errorf("read heroes: %w", err)
	}
	var h []draft.Hero
	if err := json.Unmarshal(raw, &h); err != nil {
		return nil, fmt.Errorf("read heroes: %w", err)
	}
	if h == nil {
		h = []draft.Hero{}
	}
	return h, nil
}

// readHeroSource returns the raw JSON, whether it came from the official GMS
// endpoint, the directory local image paths resolve against, and a label.
func readHeroSource(ctx context.Context, client *http.Client, opts HeroImportOptions) (raw []byte, official bool, baseDir, label string, err error) {
	source := strings.TrimSpace(opts.Source)
	if source == "" || source == OfficialHeroAPIURL || source == opts.OfficialURL {
		endpoint := opts.OfficialURL
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(officialHeroRequestBody))
		if reqErr != nil {
			return nil, false, "", "", fmt.Errorf("official hero API request: %w", reqErr)
		}
		req.Header.Set("Content-Type", "application/json;charset=UTF-8")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("x-actid", "2669607")
		req.Header.Set("authorization", "CciHBEvFRqQNHGj2djxdUSja7W4=")
		req.Header.Set("referer", "https://www.mobilelegends.com/")
		req.Header.Set("accept-language", "en-US,en;q=0.9")
		req.Header.Set("x-lang", "en")
		req.Header.Set("x-appid", "2669606")
		body, status, getErr := doSourceRequest(client, req)
		if getErr != nil {
			return nil, false, "", "", fmt.Errorf("fetch official hero list: %w", getErr)
		}
		if status != http.StatusOK {
			return nil, false, "", "", fmt.Errorf("fetch official hero list: HTTP %d", status)
		}
		return body, true, "", "official hero API", nil
	}
	if source == "-" {
		body, readErr := readLimited(os.Stdin)
		if readErr != nil {
			return nil, false, "", "", fmt.Errorf("read stdin: %w", readErr)
		}
		return body, false, "", "stdin", nil
	}
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
		if reqErr != nil {
			return nil, false, "", "", fmt.Errorf("hero source URL: %w", reqErr)
		}
		req.Header.Set("Accept", "application/json")
		body, status, getErr := doSourceRequest(client, req)
		if getErr != nil {
			return nil, false, "", "", fmt.Errorf("fetch hero list: %w", getErr)
		}
		if status != http.StatusOK {
			return nil, false, "", "", fmt.Errorf("fetch hero list: HTTP %d", status)
		}
		return body, false, "", source, nil
	}
	f, openErr := os.Open(source)
	if openErr != nil {
		return nil, false, "", "", fmt.Errorf("open hero source: %w", openErr)
	}
	defer f.Close()
	body, readErr := readLimited(f)
	if readErr != nil {
		return nil, false, "", "", fmt.Errorf("read hero source: %w", readErr)
	}
	abs, absErr := filepath.Abs(source)
	if absErr != nil {
		abs = source
	}
	return body, false, filepath.Dir(abs), source, nil
}

func doSourceRequest(client *http.Client, req *http.Request) ([]byte, int, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil, resp.StatusCode, nil
	}
	body, err := readLimited(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

func readLimited(r io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxHeroSourceSize+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxHeroSourceSize {
		return nil, fmt.Errorf("hero source exceeds %d MiB", maxHeroSourceSize>>20)
	}
	return body, nil
}

// parseHeroCandidates recognizes the official GMS response, a plain array of
// hero objects, and {"heroes":[...]}. List entries are normalized; invalid
// optional fields are reported as warnings instead of failing the import.
func parseHeroCandidates(raw []byte, official bool, sum *HeroImportSummary) ([]importCandidate, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("hero source is empty")
	}
	if official || bytes.Contains(raw, []byte(`"records"`)) {
		var env officialEnvelope
		if err := json.Unmarshal(trimmed, &env); err == nil && env.Data != nil && len(env.Data.Records) > 0 {
			return parseOfficialRecords(env, sum), nil
		}
		if official {
			return nil, errors.New("official response did not contain any hero records")
		}
	}

	var list []sourceHero
	if err := json.Unmarshal(trimmed, &list); err == nil {
		return parseSourceHeroes(list, sum)
	}
	var wrapped struct {
		Heroes []sourceHero `json:"heroes"`
	}
	if err := json.Unmarshal(trimmed, &wrapped); err == nil && wrapped.Heroes != nil {
		return parseSourceHeroes(wrapped.Heroes, sum)
	}
	return nil, errors.New("unrecognized hero source format (expected the official GMS response, a hero array, or {\"heroes\":[...]})")
}

func parseOfficialRecords(env officialEnvelope, sum *HeroImportSummary) []importCandidate {
	out := make([]importCandidate, 0, len(env.Data.Records))
	for _, rec := range env.Data.Records {
		hd := rec.Data.Hero.Data
		name := strings.TrimSpace(hd.Name)
		if name == "" {
			continue
		}
		c := importCandidate{Name: name, ImageRef: strings.TrimSpace(hd.SmallMap)}
		for _, tag := range decodeOfficialTags(hd.SortID) {
			if role := canonicalRole(tag.Data.SortTitle); role != "" {
				c.Role = role
				c.hasRole = true
				break
			}
		}
		var lanes []string
		for _, tag := range decodeOfficialTags(hd.RoadSort) {
			lane := canonicalLane(tag.Data.RoadTitle)
			if lane == "" {
				lane = canonicalLane(tag.Caption)
			}
			if lane != "" {
				lanes = append(lanes, lane)
			}
		}
		if len(lanes) > 0 {
			c.Lanes = normalizeLanes(lanes)
			c.hasLanes = true
		}
		out = append(out, c)
	}
	return out
}

// decodeOfficialTags tolerates the placeholder empty strings the live GMS API
// puts after real tag objects in sortid/roadsort arrays.
func decodeOfficialTags(raw []json.RawMessage) []officialTag {
	out := make([]officialTag, 0, len(raw))
	for _, item := range raw {
		trimmed := bytes.TrimSpace(item)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var tag officialTag
		if err := json.Unmarshal(trimmed, &tag); err == nil {
			out = append(out, tag)
		}
	}
	return out
}

func parseSourceHeroes(list []sourceHero, sum *HeroImportSummary) ([]importCandidate, error) {
	out := make([]importCandidate, 0, len(list))
	for _, sh := range list {
		name := strings.TrimSpace(sh.Name)
		if name == "" {
			sum.warnf("skipped a hero without a name")
			continue
		}
		c := importCandidate{Name: name, overwriteExisting: true}

		if rawRole := strings.TrimSpace(sh.Role); rawRole != "" {
			if role := canonicalRole(rawRole); role != "" {
				c.Role = role
				c.hasRole = true
			} else {
				sum.warnf("hero %s: invalid role %q ignored", name, rawRole)
			}
		}
		if rawRole2 := strings.TrimSpace(sh.Role2); rawRole2 != "" {
			if role := canonicalRole(rawRole2); role != "" {
				if c.hasRole && role == c.Role {
					sum.warnf("hero %s: secondary role %q duplicates the primary role; ignored", name, rawRole2)
				} else {
					c.Role2 = role
					c.hasRole2 = true
				}
			} else {
				sum.warnf("hero %s: invalid secondary role %q ignored", name, rawRole2)
			}
		}
		if rawTier := strings.TrimSpace(sh.Tier); rawTier != "" {
			if tier := canonicalTier(rawTier); tier != "" {
				c.Tier = tier
				c.hasTier = true
			} else {
				sum.warnf("hero %s: invalid tier %q ignored", name, rawTier)
			}
		}
		if len(bytes.TrimSpace(sh.Lanes)) > 0 {
			lanes, ok := parseSourceLanes(sh.Lanes)
			if !ok {
				sum.warnf("hero %s: lanes must be a list of lane names or a comma-separated string", name)
			} else if len(lanes) > 0 {
				c.Lanes = normalizeLanes(lanes)
				c.hasLanes = true
			}
		}
		if sh.CropX != nil {
			c.CropX = *sh.CropX
			c.hasCropX = true
		}
		if sh.CropY != nil {
			c.CropY = *sh.CropY
			c.hasCropY = true
		}
		for _, ref := range []string{sh.ImgURL, sh.ImageURL, sh.Img} {
			if trimmedRef := strings.TrimSpace(ref); trimmedRef != "" {
				c.ImageRef = trimmedRef
				break
			}
		}
		out = append(out, c)
	}
	return out, nil
}

func parseSourceLanes(raw json.RawMessage) ([]string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, true
	}
	var list []string
	if err := json.Unmarshal(trimmed, &list); err == nil {
		var out []string
		for _, item := range list {
			if lane := canonicalLane(item); lane != "" {
				out = append(out, lane)
			}
		}
		return out, true
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		fields := strings.FieldsFunc(text, func(r rune) bool {
			return r == ',' || r == '|' || r == '/' || r == ' ' || r == '\t' || r == ';'
		})
		var out []string
		for _, item := range fields {
			if lane := canonicalLane(item); lane != "" {
				out = append(out, lane)
			}
		}
		return out, true
	}
	return nil, false
}

func canonicalRole(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "fighter":
		return "Fighter"
	case "mage":
		return "Mage"
	case "marksman":
		return "Marksman"
	case "assassin":
		return "Assassin"
	case "tank":
		return "Tank"
	case "support":
		return "Support"
	}
	return ""
}

func canonicalTier(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "S":
		return "S"
	case "A":
		return "A"
	case "B":
		return "B"
	case "C":
		return "C"
	}
	return ""
}

func canonicalLane(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "exp", "exp lane", "experience":
		return "EXP"
	case "jungle", "jg":
		return "Jungle"
	case "mid", "mid lane":
		return "Mid"
	case "gold", "gold lane":
		return "Gold"
	case "roam", "roamer":
		return "Roam"
	}
	return ""
}

var laneOrder = []string{"EXP", "Jungle", "Mid", "Gold", "Roam"}

// normalizeLanes keeps only known lanes, removes duplicates, and returns them
// in the canonical order used by the admin editor.
func normalizeLanes(lanes []string) []string {
	set := make(map[string]bool, len(lanes))
	for _, lane := range lanes {
		if c := canonicalLane(lane); c != "" {
			set[c] = true
		}
	}
	var out []string
	for _, lane := range laneOrder {
		if set[lane] {
			out = append(out, lane)
		}
	}
	return out
}

func clampCrop(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 50
	}
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return math.Round(v*100) / 100
}

// resolveImageRef turns an image reference from a hero source into a local
// content-addressed /assets/... URL. Supported references: existing /assets/
// paths, data:image URIs, http(s) URLs (including protocol-relative), and
// local file paths (resolved against baseDir for relative paths).
func resolveImageRef(ctx context.Context, assetsStore *assets.Store, baseDir, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", nil
	}
	if strings.HasPrefix(ref, "/assets/") {
		return ref, nil
	}
	if strings.HasPrefix(ref, "data:") {
		b, ok := decodeDataImage(ref)
		if !ok {
			return "", errors.New("unsupported data URI")
		}
		return assetsStore.SaveBytes(b, assets.KindHeroPortrait)
	}
	if strings.HasPrefix(ref, "//") {
		ref = "https:" + ref
	}
	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		return assetsStore.ImportURL(ctx, ref, assets.KindHeroPortrait)
	}
	path := ref
	if strings.HasPrefix(path, "file://") {
		path = strings.TrimPrefix(path, "file://")
	}
	// Local files never legitimately start with "/assets/", so relative
	// references are safe to resolve against baseDir.
	if !filepath.IsAbs(path) && baseDir != "" {
		path = filepath.Join(baseDir, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read image file: %w", err)
	}
	return assetsStore.SaveBytes(data, assets.KindHeroPortrait)
}
