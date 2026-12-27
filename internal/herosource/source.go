// Package herosource pulls hero data from the official Mobile Legends feed
// (primary), the Mobile Legends Fandom MediaWiki API (fallback) or a local
// fixture (tests), behind one interface.
//
// Field names are never assumed: the official adapter decodes the GMS
// envelope loosely, walks the nested "hero.data" object, skips the empty
// string placeholders the live API appends to tag arrays, and keeps whatever
// extra fields it finds in RemoteHero.Extra so the admin can show them
// read-only.
package herosource

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// SourceKind is the selector used by the API and CLI.
type SourceKind string

const (
	KindOfficial SourceKind = "official"
	KindFandom   SourceKind = "fandom"
	KindFixture  SourceKind = "fixture"
)

// HeroSource is the single adapter interface.
type HeroSource interface {
	Name() SourceKind
	List(ctx context.Context) ([]RemoteHero, error)
	Detail(ctx context.Context, remoteID string) (RemoteHeroDetail, error)
}

// RemoteHero is one hero normalized from any source.
type RemoteHero struct {
	Source SourceKind `json:"source"`
	// ID is the stable identity inside its source ("official:133",
	// "fandom:Miya").
	ID string `json:"id"`
	// Number is the numeric game hero id when the source provides one.
	Number int    `json:"number,omitempty"`
	Name   string `json:"name"`
	Roles  []string
	// Lanes are the game's lane/road tags (EXP, Jungle, Mid, Gold, Roam)
	// after canonicalization; RawLanes keeps the source wording.
	Lanes    []string
	RawLanes []string
	// AvatarURL is the small square icon; PortraitURL is the larger art.
	// Either may be empty.
	AvatarURL   string
	PortraitURL string
	// PortraitCandidates lists every official art field URL in ranked order
	// (the first is PortraitURL). Used by the portrait fetch fallback chain.
	PortraitCandidates []string
	// Extra holds unknown source fields for read-only display.
	Extra map[string]any
}

// RemoteHeroDetail extends RemoteHero with detail-endpoint fields.
type RemoteHeroDetail struct {
	RemoteHero
	Specialties []string
	Difficulty  string
	SplashURL   string
	Story       string
}

// MarshalJSON keeps []string fields as [] rather than null.
func (h RemoteHero) MarshalJSON() ([]byte, error) {
	type alias RemoteHero
	a := alias(h)
	if a.Roles == nil {
		a.Roles = []string{}
	}
	if a.Lanes == nil {
		a.Lanes = []string{}
	}
	if a.RawLanes == nil {
		a.RawLanes = []string{}
	}
	return json.Marshal(a)
}

// Options configure the HTTP-backed adapters.
type Options struct {
	BaseURL string
	// Endpoint overrides the complete official URL (tests).
	Endpoint string
	AppID    string
	ActID    string
	Auth     string
	Referer  string
	Lang     string
}

// ErrNotConfigured is returned when an adapter needs credentials the operator
// has not provided.
var ErrNotConfigured = errors.New("hero source is not configured")

// ErrNotFound is returned by Detail when the remote hero does not exist.
var ErrNotFound = errors.New("remote hero not found")

// --- Official GMS API ------------------------------------------------------

// Official is the JSON API behind https://www.mobilelegends.com/hero
// (host api.gms.moontontech.com). The credentials are configuration, never
// hardcoded: copy appId/sourceId/authorization from the browser dev-tools
// Network tab when the official values rotate.
type Official struct {
	opts Options
	post func(ctx context.Context, url string, body []byte) ([]byte, error)
	// lastRaw keeps the most recent list response so role/lane icon URLs can
	// be discovered from the real payload without a second request.
	lastRaw []byte
}

// NewOfficial builds the official adapter. post is normally the hygiene HTTP
// client; tests pass a function over a fake server.
func NewOfficial(opts Options, post func(ctx context.Context, url string, body []byte) ([]byte, error)) *Official {
	if opts.Referer == "" {
		opts.Referer = "https://www.mobilelegends.com/hero"
	}
	if opts.Lang == "" {
		opts.Lang = "en"
	}
	return &Official{opts: opts, post: post}
}

func (o *Official) Name() SourceKind { return KindOfficial }

// Endpoint returns the list URL for the configured appId/sourceId.
func (o *Official) Endpoint() string {
	if o.opts.Endpoint != "" {
		return o.opts.Endpoint
	}
	base := o.opts.BaseURL
	if base == "" {
		base = "https://api.gms.moontontech.com"
	}
	return strings.TrimRight(base, "/") + "/api/gms/source/" + o.opts.AppID + "/" + o.opts.ActID
}

// Configured reports whether the adapter has enough credentials to run.
func (o *Official) Configured() bool {
	// The transport enforces HTTPS in production; an explicit Endpoint
	// override is what tests use against an httptest server.
	return o.opts.Auth != "" && o.post != nil &&
		(o.opts.Endpoint != "" || (o.opts.AppID != "" && o.opts.ActID != ""))
}

// OfficialListBody is the list payload the site sends (fields are requested
// explicitly because the API ignores unknown names).
const OfficialListBody = `{"pageSize":200,"pageIndex":1,"filters":[],"sorts":[{"data":{"field":"hero_id","order":"desc"},"type":"sequence"}],"fields":["id","hero_id","hero.data","hero.data.name","hero.data.smallmap","hero.data.sortid","hero.data.roadsort"],"object":[]}`

func (o *Official) List(ctx context.Context) ([]RemoteHero, error) {
	if !o.Configured() {
		return nil, fmt.Errorf("%w: set MLBB_API_APP_ID, MLBB_API_SOURCE_IDS and MLBB_API_AUTHORIZATION", ErrNotConfigured)
	}
	body, err := o.post(ctx, o.Endpoint(), []byte(OfficialListBody))
	if err != nil {
		return nil, fmt.Errorf("official hero list: %w", err)
	}
	o.lastRaw = append([]byte(nil), body...)
	return ParseOfficial(body)
}

// RoleIconCandidates returns every role/lane icon URL discovered in the last
// list response, keyed by canonical role or lane name. Discovery walks the
// actual tag objects instead of hard-coding a field name.
func (o *Official) RoleIconCandidates() map[string]string {
	return ParseOfficialRoleIcons(o.lastRaw)
}

// ParseOfficialRoleIcons discovers role and lane icon URLs from an official
// GMS response. Any tag object whose string values name a known role/lane
// and that also carries an image-looking URL contributes that URL. The first
// URL found for a role wins.
func ParseOfficialRoleIcons(raw []byte) map[string]string {
	out := map[string]string{}
	if len(bytes.TrimSpace(raw)) == 0 {
		return out
	}
	var root any
	if err := json.Unmarshal(raw, &root); err != nil {
		return out
	}
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case []any:
			for _, it := range t {
				walk(it)
			}
		case map[string]any:
			// A tag object carries its title under "data" (possibly nested)
			// or "caption"; image URLs may live in the same object.
			var titles, images []string
			for k, val := range t {
				switch vv := val.(type) {
				case string:
					lk := strings.ToLower(k)
					if lk == "caption" || lk == "title" || lk == "name" || lk == "text" {
						titles = append(titles, vv)
					}
					if looksLikeImageValue(strings.TrimSpace(vv)) {
						images = append(images, normalizeImageURL(strings.TrimSpace(vv)))
					}
				case map[string]any:
					if strings.EqualFold(k, "data") {
						for dk, dv := range vv {
							if ds, ok := dv.(string); ok {
								if looksLikeImageValue(strings.TrimSpace(ds)) {
									images = append(images, normalizeImageURL(strings.TrimSpace(ds)))
								} else {
									titles = append(titles, ds)
									_ = dk
								}
							}
						}
					}
				}
			}
			for _, title := range titles {
				key := ""
				if r := CanonicalRole(title); r != "" {
					key = r
				} else if l := CanonicalLane(title); l != "" {
					key = l
				}
				if key == "" {
					continue
				}
				if _, ok := out[key]; ok {
					continue
				}
				for _, img := range images {
					if img != "" {
						out[key] = img
						break
					}
				}
			}
			for _, val := range t {
				walk(val)
			}
		}
	}
	walk(root)
	return out
}

// Detail fetches one hero from the list response (the public list carries
// everything this app needs; the detail endpoint shape varies per source).
func (o *Official) Detail(ctx context.Context, remoteID string) (RemoteHeroDetail, error) {
	list, err := o.List(ctx)
	if err != nil {
		return RemoteHeroDetail{}, err
	}
	for _, h := range list {
		if h.ID == remoteID || strconv.Itoa(h.Number) == strings.TrimPrefix(remoteID, "official:") {
			return detailFrom(h), nil
		}
	}
	return RemoteHeroDetail{}, ErrNotFound
}

// ParseOfficial decodes the GMS envelope into normalized heroes.
func ParseOfficial(raw []byte) ([]RemoteHero, error) {
	records, err := officialRecords(raw)
	if err != nil {
		return nil, err
	}
	out := make([]RemoteHero, 0, len(records))
	for _, rec := range records {
		var r struct {
			Data struct {
				Hero   map[string]json.RawMessage `json:"hero"`
				HeroID json.RawMessage            `json:"hero_id"`
			} `json:"data"`
			HeroID   json.RawMessage `json:"hero_id"`
			RecordID json.RawMessage `json:"id"`
		}
		if err := json.Unmarshal(rec, &r); err != nil {
			continue
		}
		rawHero, ok := r.Data.Hero["data"]
		if !ok {
			continue
		}
		var hero map[string]json.RawMessage
		if err := json.Unmarshal(rawHero, &hero); err != nil {
			continue
		}
		h := RemoteHero{Source: KindOfficial, Extra: map[string]any{}}
		h.Number = parseInt(rawString(r.Data.HeroID))
		if h.Number <= 0 {
			h.Number = parseInt(rawString(r.HeroID))
		}
		h.Name = strings.TrimSpace(rawString(hero["name"]))
		if h.Name == "" {
			continue
		}
		if h.Number > 0 {
			h.ID = "official:" + strconv.Itoa(h.Number)
		} else {
			h.ID = "official:name:" + strings.ToLower(h.Name)
		}
		h.AvatarURL = normalizeImageURL(rawString(hero["smallmap"]))
		// Discover image fields dynamically instead of hard-coding a single
		// portrait key. MLBB_PORTRAIT_FIELDS overrides the priority order.
		fieldNames := make([]string, 0, len(hero))
		for k := range hero {
			fieldNames = append(fieldNames, k)
		}
		seenURL := map[string]bool{}
		for _, key := range RankImageFields(fieldNames) {
			rawVal := strings.TrimSpace(rawString(hero[key]))
			if !looksLikeImageValue(rawVal) {
				continue
			}
			v := normalizeImageURL(rawVal)
			if v == "" || v == h.AvatarURL || seenURL[v] {
				continue
			}
			seenURL[v] = true
			if h.PortraitURL == "" {
				h.PortraitURL = v
				if h.Extra == nil {
					h.Extra = map[string]any{}
				}
				h.Extra["portraitField"] = key
			}
			h.PortraitCandidates = append(h.PortraitCandidates, v)
		}
		h.Roles = rolesFromTags(hero["sortid"], "sort_title")
		h.RawLanes, h.Lanes = lanesFromTags(hero["roadsort"])
		// Keep every other scalar field for the read-only INFO panel.
		for k, v := range hero {
			switch k {
			case "name", "smallmap", "sortid", "roadsort", "cover", "large_map", "splash":
				continue
			}
			var any1 any
			if json.Unmarshal(v, &any1) == nil {
				h.Extra[k] = any1
			}
		}
		if len(h.Extra) == 0 {
			h.Extra = nil
		}
		out = append(out, h)
	}
	return out, nil
}

// officialRecords accepts the list wrapper object ({"data":{"records":[…]}}),
// a bare records array, or a bare hero array.
func officialRecords(raw []byte) ([]json.RawMessage, error) {
	var env struct {
		Data *struct {
			Records []json.RawMessage `json:"records"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err == nil && env.Data != nil && len(env.Data.Records) > 0 {
		return env.Data.Records, nil
	}
	var recs []json.RawMessage
	if err := json.Unmarshal(raw, &recs); err == nil && len(recs) > 0 {
		// Older recordings use a flat {name, heroid, key} array.
		var probe struct {
			Name   string `json:"name"`
			HeroID string `json:"heroid"`
		}
		if json.Unmarshal(recs[0], &probe) == nil && probe.Name != "" && probe.HeroID != "" {
			flat := make([]json.RawMessage, 0, len(recs))
			for _, it := range recs {
				var f struct {
					Name   string `json:"name"`
					HeroID string `json:"heroid"`
					Key    string `json:"key"`
				}
				if json.Unmarshal(it, &f) != nil || f.Name == "" {
					continue
				}
				wrapped := map[string]any{"data": map[string]any{
					"hero":    map[string]any{"data": map[string]any{"name": f.Name, "smallmap": f.Key}},
					"hero_id": f.HeroID,
				}}
				b, _ := json.Marshal(wrapped)
				flat = append(flat, b)
			}
			return flat, nil
		}
		return recs, nil
	}
	return nil, errors.New("official response has no hero records")
}

// rolesFromTags reads a tag array such as hero.data.sortid, skipping the ""
// placeholders the live API appends.
func rolesFromTags(raw json.RawMessage, titleKey string) []string {
	var seen = map[string]bool{}
	roles := []string{}
	for _, tag := range tagTitles(raw, titleKey) {
		if r := CanonicalRole(tag); r != "" && !seen[r] {
			seen[r] = true
			roles = append(roles, r)
		}
	}
	return roles
}

func lanesFromTags(raw json.RawMessage) (rawLanes, lanes []string) {
	seen := map[string]bool{}
	rawLanes = []string{}
	lanes = []string{}
	for _, tag := range tagTitles(raw, "road_sort_title") {
		if tag == "" {
			continue
		}
		rawLanes = append(rawLanes, tag)
		if l := CanonicalLane(tag); l != "" && !seen[l] {
			seen[l] = true
			lanes = append(lanes, l)
		}
	}
	lanes = SortLanes(lanes)
	return rawLanes, lanes
}

// tagTitles walks an array of tag objects and returns data[titleKey], plus
// the caption when the title is missing. Empty strings and nulls are skipped.
func tagTitles(raw json.RawMessage, titleKey string) []string {
	if len(raw) == 0 {
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		trimmed := bytes.TrimSpace(it)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var tag struct {
			Data struct {
				Sort string `json:"sort_title"`
				Road string `json:"road_sort_title"`
			} `json:"data"`
			Caption string `json:"caption"`
		}
		if err := json.Unmarshal(trimmed, &tag); err != nil {
			continue
		}
		title := tag.Data.Road
		if titleKey == "sort_title" {
			title = tag.Data.Sort
		}
		if strings.TrimSpace(title) == "" {
			title = tag.Caption
		}
		if strings.TrimSpace(title) == "" {
			continue
		}
		out = append(out, title)
	}
	return out
}

// rawString decodes a JSON scalar, tolerating numbers and null.
func rawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		return n.String()
	}
	return ""
}

func looksLikeImageValue(v string) bool {
	l := strings.ToLower(v)
	return strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://") ||
		strings.HasPrefix(l, "//") || strings.HasPrefix(l, "data:image/")
}

func parseInt(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0
	}
	return n
}

// normalizeImageURL upgrades protocol-relative URLs (//host/path) to https.
func normalizeImageURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		return "https:" + raw
	}
	if strings.HasPrefix(raw, "http://") {
		return "https://" + strings.TrimPrefix(raw, "http://")
	}
	return raw
}

func detailFrom(h RemoteHero) RemoteHeroDetail {
	d := RemoteHeroDetail{RemoteHero: h}
	if h.Extra != nil {
		if sp, ok := h.Extra["specialty"].(string); ok {
			for _, s := range strings.Split(sp, ",") {
				if s = strings.TrimSpace(s); s != "" {
					d.Specialties = append(d.Specialties, s)
				}
			}
		}
		if diff, ok := h.Extra["difficulty"].(string); ok {
			d.Difficulty = diff
		}
	}
	d.SplashURL = h.PortraitURL
	return d
}

// --- Fandom MediaWiki API --------------------------------------------------

// Fandom queries the public MediaWiki API of the Mobile Legends wiki.
type Fandom struct {
	opts Options
	get  func(ctx context.Context, url string) ([]byte, error)
}

// FandomPage is the wiki page that lists every hero. Its wikitext only
// transcludes the real table, so the parser follows the template chain:
// List_of_heroes → Template:List of heroes → rendered HTML table.
const FandomPage = "List_of_heroes"

// fandomTranscludedTemplates are the template names the list page is built
// from (followed until the rendered HTML contains a hero table).
var fandomTranscludedTemplates = []string{"List of heroes"}

func NewFandom(opts Options, get func(ctx context.Context, url string) ([]byte, error)) *Fandom {
	if opts.BaseURL == "" {
		opts.BaseURL = "https://mobile-legends.fandom.com"
	}
	return &Fandom{opts: opts, get: get}
}

func (f *Fandom) Name() SourceKind { return KindFandom }

func (f *Fandom) Configured() bool { return f.get != nil }

func (f *Fandom) apiURL(params string) string {
	return strings.TrimRight(f.opts.BaseURL, "/") + "/api.php?" + params + "&format=json&formatversion=2"
}

// List downloads the wikitext of the hero list page and walks the templates
// it transcludes until the rendered HTML yields the hero table.
func (f *Fandom) List(ctx context.Context) ([]RemoteHero, error) {
	if f.get == nil {
		return nil, ErrNotConfigured
	}
	var lastErr error
	pages := append([]string{FandomPage}, fandomTranscludedTemplates...)
	for _, page := range pages {
		body, err := f.get(ctx, f.apiURL("action=parse&prop=wikitext&page="+urlQueryEscape(page)))
		if err != nil {
			lastErr = err
			continue
		}
		heroes, perr := ParseFandom(body, f.opts.BaseURL)
		if perr == nil && len(heroes) > 0 {
			return heroes, nil
		}
		lastErr = perr
	}
	// The wikitext path failed (tables are often templates): render the list
	// page as HTML and read the table directly.
	for _, page := range pages {
		body, err := f.get(ctx, f.apiURL("action=parse&prop=text&page="+urlQueryEscape(page)))
		if err != nil {
			lastErr = err
			continue
		}
		heroes, perr := ParseFandomHTML(body, f.opts.BaseURL)
		if perr == nil && len(heroes) > 0 {
			return heroes, nil
		}
		lastErr = perr
	}
	if lastErr == nil {
		lastErr = errors.New("no heroes found on the fandom page")
	}
	return nil, fmt.Errorf("fandom hero list: %w", lastErr)
}

// urlQueryEscape encodes a page title for a query string.
func urlQueryEscape(s string) string {
	return strings.NewReplacer(" ", "%20", "'", "%27", "&", "%26", "?", "%3F", "#", "%23").Replace(s)
}

// Detail returns the same record (the list page carries portrait files).
func (f *Fandom) Detail(ctx context.Context, remoteID string) (RemoteHeroDetail, error) {
	list, err := f.List(ctx)
	if err != nil {
		return RemoteHeroDetail{}, err
	}
	for _, h := range list {
		if h.ID == remoteID {
			return detailFrom(h), nil
		}
	}
	return RemoteHeroDetail{}, ErrNotFound
}

// ParseFandom extracts heroes from the wikitext of a list page (rows or
// headings). The live list page only transcludes a template, which
// ParseFandomHTML handles instead.
func ParseFandom(raw []byte, baseURL string) ([]RemoteHero, error) {
	var env struct {
		Parse struct {
			Wikitext string `json:"wikitext"`
			Title    string `json:"title"`
		} `json:"parse"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("fandom response: %w", err)
	}
	text := env.Parse.Wikitext
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("fandom page has no wikitext")
	}
	base := strings.TrimRight(baseURL, "/")
	seen := map[string]bool{}
	out := []RemoteHero{}
	for _, line := range strings.Split(text, "\n") {
		name, file := fandomHeroLine(line)
		if name == "" || seen[strings.ToLower(name)] {
			continue
		}
		seen[strings.ToLower(name)] = true
		h := RemoteHero{
			Source: KindFandom,
			ID:     "fandom:" + name,
			Name:   name,
			Roles:  []string{},
			Lanes:  []string{},
		}
		if file != "" {
			u := base + "/wiki/Special:FilePath/" + strings.ReplaceAll(file, " ", "_")
			h.AvatarURL = u
			h.PortraitURL = u
		}
		out = append(out, h)
	}
	if len(out) == 0 {
		return nil, errors.New("no heroes found on the fandom page")
	}
	return out, nil
}

// fandomHTMLRowRE matches "<td>…</td>" cells and row/cell boundaries in the
// rendered wiki table.
var (
	fandomCellRE = regexp.MustCompile(`(?is)<t[dh]\b[^>]*>(.*?)</t[dh]>`)
	fandomLinkRE = regexp.MustCompile(`(?is)<a\b[^>]*href="/wiki/([^"#]+)"[^>]*>(.*?)</a>`)
	fandomImgRE  = regexp.MustCompile(`(?is)<img\b[^>]*src="([^"]+)"[^>]*>`)
	fandomTagRE  = regexp.MustCompile(`(?is)<[^>]+>`)
)

// ParseFandomHTML reads the rendered hero table: hero name (first non-file
// wiki link), icon (an img src) and role/lane cells.
func ParseFandomHTML(raw []byte, baseURL string) ([]RemoteHero, error) {
	var env struct {
		Parse struct {
			Text  string `json:"text"`
			Title string `json:"title"`
		} `json:"parse"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("fandom response: %w", err)
	}
	html := env.Parse.Text
	if strings.TrimSpace(html) == "" {
		return nil, errors.New("fandom page has no rendered HTML")
	}
	seen := map[string]bool{}
	out := []RemoteHero{}
	for _, row := range splitFandomRows(html) {
		cells := fandomCellRE.FindAllStringSubmatch(row, -1)
		if len(cells) < 3 {
			continue
		}
		h, ok := fandomHeroFromCells(cells)
		if !ok || seen[strings.ToLower(h.Name)] {
			continue
		}
		seen[strings.ToLower(h.Name)] = true
		out = append(out, h)
	}
	if len(out) == 0 {
		return nil, errors.New("no hero rows found in the fandom table")
	}
	return out, nil
}

// splitFandomRows splits rendered table HTML into <tr> … </tr> chunks.
func splitFandomRows(html string) []string {
	var rows []string
	lower := strings.ToLower(html)
	pos := 0
	for {
		start := strings.Index(lower[pos:], "<tr")
		if start < 0 {
			break
		}
		start += pos
		end := strings.Index(lower[start:], "</tr>")
		if end < 0 {
			break
		}
		end += start
		rows = append(rows, html[start:end])
		pos = end + len("</tr>")
	}
	return rows
}

func fandomHeroFromCells(cells [][]string) (RemoteHero, bool) {
	// Header rows only contain the column labels.
	for _, cell := range cells {
		plain := fandomPlain(cell[1])
		if strings.EqualFold(plain, "hero order") || strings.EqualFold(plain, "role(s)") ||
			strings.EqualFold(plain, "specialty(ies)") || strings.EqualFold(plain, "lane recommendation(s)") {
			return RemoteHero{}, false
		}
	}
	nameIdx := -1
	for i := 0; i+1 < len(cells); i++ {
		plain := fandomPlain(cells[i][1])
		if plain == "" || isFandomNumber(plain) || strings.Contains(strings.ToLower(plain), "icon") {
			continue
		}
		if isFandomNumber(fandomPlain(cells[i+1][1])) {
			nameIdx = i
			break
		}
	}
	if nameIdx < 0 {
		return RemoteHero{}, false
	}
	name := fandomPlain(cells[nameIdx][1])
	if idx := strings.IndexByte(name, ','); idx > 0 {
		name = strings.TrimSpace(name[:idx])
	}
	if name == "" {
		return RemoteHero{}, false
	}
	icon := ""
	for _, cell := range cells {
		lower := strings.ToLower(cell[1])
		if strings.Contains(lower, "icon") || strings.Contains(lower, "mw:file") {
			if icon = fandomHeroImage(cell[1]); icon != "" {
				break
			}
		}
	}
	roles := []string{}
	lanes := []string{}
	// Column layout: …, Hero, Hero order, Role(s), Specialty(ies), Lane
	// Recommendation(s), … — read the two cells after the order number.
	if nameIdx+3 < len(cells) {
		roles = append(roles, fandomCanonical(fandomPlain(cells[nameIdx+2][1]))...)
		for j := nameIdx + 3; j < len(cells); j++ {
			if lane := fandomLane(fandomPlain(cells[j][1])); lane != "" {
				lanes = append(lanes, lane)
				break
			}
		}
	}
	h := RemoteHero{
		Source: KindFandom, ID: "fandom:" + name, Name: name,
		Roles: dedupeStrings(roles), Lanes: SortLanes(dedupeStrings(lanes)),
	}
	if icon != "" {
		h.AvatarURL = icon
		h.PortraitURL = icon
	}
	return h, true
}

// fandomLazySRCRE matches Fandom's lazy-loading placeholders: the real file
// URL lives in data-src while src holds a tiny transparent data: GIF.
var fandomLazySRCRE = regexp.MustCompile(`(?is)\bdata-src="([^"]+)"`)

// fandomDataSrcRE is the src attribute of an <img> regardless of attribute
// order (data-src comes after src in Fandom's rendered table).
var fandomDataSrcRE = regexp.MustCompile(`(?is)<img\b[^>]*?\bsrc="([^"]+)"[^>]*>`)

// fandomHeroImage returns the real image URL of a hero cell. Fandom renders
// most table icons as lazy-loaded images whose src is a data: placeholder and
// whose data-src holds the actual file, so src is only used when it is a real
// URL. Lazy rows are requested at 256 px instead of the 50 px table icon.
func fandomHeroImage(cell string) string {
	u := ""
	for _, tag := range strings.Split(cell, "<img")[1:] {
		if m := fandomLazySRCRE.FindStringSubmatch(tag); m != nil {
			u = m[1]
		} else if m := fandomDataSrcRE.FindStringSubmatch("<img" + tag); m != nil {
			u = m[1]
		}
		if u == "" || strings.HasPrefix(strings.ToLower(strings.TrimSpace(u)), "data:") {
			u = ""
			continue
		}
		break
	}
	if u == "" {
		return ""
	}
	u = strings.ReplaceAll(u, "&amp;", "&")
	if strings.HasPrefix(u, "//") {
		u = "https:" + u
	}
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return ""
	}
	// Request a larger thumbnail than the 50 px table icon.
	u = strings.Replace(u, "scale-to-width-down/50", "scale-to-width-down/256", 1)
	return u
}

// fandomPlain strips tags and collapses whitespace in one table cell.
func fandomPlain(inner string) string {
	return strings.Join(strings.Fields(fandomTagRE.ReplaceAllString(inner, " ")), " ")
}

// fandomCanonical splits a "Fighter/Assassin" style cell into roles.
func fandomCanonical(plain string) []string {
	out := []string{}
	for _, part := range strings.Split(plain, "/") {
		if role := CanonicalRole(part); role != "" {
			out = append(out, role)
		}
	}
	return out
}

// fandomLane reads a lane recommendation cell ("Gold Lane", "Roam, Mid").
func fandomLane(plain string) string {
	for _, part := range strings.Split(plain, "/") {
		if lane := CanonicalLane(part); lane != "" {
			return lane
		}
	}
	return ""
}

func isFandomNumber(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// fandomHeroLine understands the common row shapes of the hero list table:
//
//	| [[Miya]] || [[File:Miya.png]]
//	| Miya
func fandomHeroLine(line string) (name, file string) {
	s := strings.TrimSpace(line)
	if !strings.HasPrefix(s, "|") || strings.HasPrefix(s, "|-") || strings.HasPrefix(s, "|}") {
		return "", ""
	}
	s = strings.TrimPrefix(s, "|")
	// Skip cells that only style the row.
	if strings.Contains(strings.ToLower(s), "class=") && !strings.Contains(s, "[[") {
		return "", ""
	}
	// File links: [[File:X.png|...]] or [[Image:X.png]]
	lower := strings.ToLower(s)
	for _, prefix := range []string{"file:", "image:"} {
		idx := strings.Index(lower, "[["+prefix)
		if idx < 0 {
			idx = strings.Index(lower, "[["+prefix+" ")
		}
		if idx >= 0 {
			rest := s[idx+2:]
			if end := strings.Index(rest, "]]"); end > 0 {
				f := rest[:end]
				f = f[strings.IndexByte(f, ':')+1:]
				if i := strings.IndexByte(f, '|'); i >= 0 {
					f = f[:i]
				}
				file = strings.TrimSpace(f)
			}
			break
		}
	}
	// Hero name: first [[Name]] link that is not a file/category.
	for {
		idx := strings.Index(s, "[[")
		if idx < 0 {
			break
		}
		rest := s[idx+2:]
		end := strings.Index(rest, "]]")
		if end < 0 {
			break
		}
		inner := rest[:end]
		s = rest[end+2:]
		if i := strings.IndexByte(inner, '|'); i >= 0 {
			inner = inner[:i]
		}
		l := strings.ToLower(inner)
		if strings.HasPrefix(l, "file:") || strings.HasPrefix(l, "image:") || strings.HasPrefix(l, "category:") ||
			strings.HasPrefix(l, "template:") {
			continue
		}
		inner = strings.TrimSpace(inner)
		if inner == "" || strings.Contains(inner, ":") {
			continue
		}
		return inner, file
	}
	return "", file
}

// --- Normalization helpers -------------------------------------------------

// roleAliases maps source tag spellings onto the six catalog roles.
var roleAliases = map[string]string{
	"fighter": "Fighter", "mage": "Mage", "marksman": "Marksman", "mm": "Marksman",
	"assassin": "Assassin", "assasin": "Assassin", "tank": "Tank", "support": "Support",
	"healer": "Support",
}

// laneAliases maps road tags onto the five catalog lanes.
var laneAliases = map[string]string{
	"exp": "EXP", "exp lane": "EXP", "exp lane / offline": "EXP", "experience": "EXP",
	"jungle": "Jungle", "jg": "Jungle", "mid": "Mid", "mid lane": "Mid", "middle": "Mid",
	"gold": "Gold", "gold lane": "Gold", "roam": "Roam", "roamer": "Roam", "support lane": "Roam",
}

// CanonicalRole normalizes a role tag. Tags like "3assassin" or "刺客" that
// merely contain a role word still map when possible.
func CanonicalRole(s string) string {
	t := strings.ToLower(strings.TrimSpace(s))
	if r, ok := roleAliases[t]; ok {
		return r
	}
	for alias, role := range roleAliases {
		if strings.Contains(t, alias) {
			return role
		}
	}
	return ""
}

// CanonicalLane normalizes a lane tag.
func CanonicalLane(s string) string {
	t := strings.ToLower(strings.TrimSpace(s))
	if l, ok := laneAliases[t]; ok {
		return l
	}
	for alias, lane := range laneAliases {
		if strings.Contains(t, alias) {
			return lane
		}
	}
	return ""
}

var laneOrder = []string{"EXP", "Jungle", "Mid", "Gold", "Roam"}

// SortLanes returns lanes in the canonical admin order.
func SortLanes(lanes []string) []string {
	set := map[string]bool{}
	for _, l := range lanes {
		set[l] = true
	}
	out := []string{}
	for _, l := range laneOrder {
		if set[l] {
			out = append(out, l)
		}
	}
	return out
}

// PrimaryRoles returns up to two roles for the Hero catalog (Role, Role2).
func PrimaryRoles(roles []string) (string, string) {
	clean := dedupeStrings(roles)
	first, second := "", ""
	for _, r := range clean {
		if first == "" {
			first = r
			continue
		}
		if second == "" && r != first {
			second = r
		}
	}
	if first == "" {
		first = "Fighter"
	}
	return first, second
}

// SortedNames is a helper for deterministic diffs in logs and tests.
func SortedNames(list []RemoteHero) []string {
	out := make([]string, 0, len(list))
	for _, h := range list {
		out = append(out, h.Name)
	}
	sort.Strings(out)
	return out
}
