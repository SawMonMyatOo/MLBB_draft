package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"mlbb-draft/internal/assets"
	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/media"
	"mlbb-draft/internal/netfetch"
)

// RoleIcon is one entry of the role icon picker.
type RoleIcon struct {
	Key    string `json:"key"`             // canonical role/lane name ("EXP", "Jungle", "Tank"…)
	Slug   string `json:"slug"`            // filename stem ("exp", "jungle", "tank"…)
	Kind   string `json:"kind"`            // "lane" | "hero"
	Source string `json:"source"`          // "uploaded" | "imported" | "bundled"
	Media  string `json:"media,omitempty"` // chosen Media Library item id (uploaded only)
	URL    string `json:"url"`             // resolved icon URL
}

// roleIconDefs lists every supported role icon in display order.
var roleIconDefs = []struct {
	Key  string
	Slug string
	Kind string
}{
	{"EXP", "exp", "lane"},
	{"Jungle", "jungle", "lane"},
	{"Mid", "mid", "lane"},
	{"Gold", "gold", "lane"},
	{"Roam", "roam", "lane"},
	{"Tank", "tank", "hero"},
	{"Fighter", "fighter", "hero"},
	{"Assassin", "assassin", "hero"},
	{"Mage", "mage", "hero"},
	{"Marksman", "marksman", "hero"},
	{"Support", "support", "hero"},
}

// roleIconSlug canonicalizes a role/lane name (or filename stem) to its slug.
func roleIconSlug(role string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(role))
	s = strings.ReplaceAll(s, "_", "-")
	s = strings.ReplaceAll(s, " ", "-")
	for _, p := range []string{"icon-", "role-", "lane-"} {
		s = strings.TrimPrefix(s, p)
	}
	s = strings.TrimSuffix(s, "-icon")
	switch s {
	case "exp", "experience", "exp-lane", "experience-lane", "xp":
		return "exp", true
	case "jungle", "jungler", "jungle-lane":
		return "jungle", true
	case "mid", "mid-lane", "middle", "middle-lane":
		return "mid", true
	case "gold", "gold-lane", "goldlaner":
		return "gold", true
	case "roam", "roamer", "roaming", "roam-lane":
		return "roam", true
	case "tank":
		return "tank", true
	case "fighter", "fighter-lane":
		return "fighter", true
	case "assassin", "assasin":
		return "assassin", true
	case "mage":
		return "mage", true
	case "marksman", "mm":
		return "marksman", true
	case "support", "supporter":
		return "support", true
	}
	return "", false
}

// canonicalRoleKey returns the display key ("Jungle", "Tank"…) for a role.
func canonicalRoleKey(role string) (string, bool) {
	slug, ok := roleIconSlug(role)
	if !ok {
		return "", false
	}
	for _, d := range roleIconDefs {
		if d.Slug == slug {
			return d.Key, true
		}
	}
	return "", false
}

// parseRoleIconMap parses the persisted JSON map and canonicalizes its keys
// to slugs. Invalid entries are dropped.
func parseRoleIconMap(raw string) map[string]string {
	out := map[string]string{}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return out
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return out
	}
	for k, v := range m {
		slug, ok := roleIconSlug(k)
		v = strings.TrimSpace(v)
		if !ok || v == "" {
			continue
		}
		out[slug] = v
	}
	return out
}

func encodeRoleIconMap(m map[string]string) string {
	if len(m) == 0 {
		return ""
	}
	b, err := json.Marshal(m)
	if err != nil {
		return ""
	}
	return string(b)
}

// resolveRoleIconRef turns a stored reference (media id or relative URL)
// into a servable URL. Only app-relative URLs and Media Library items are
// accepted; anything else (javascript:, external URLs) is ignored.
func (s *Service) resolveRoleIconRef(ref string) (string, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", false
	}
	if strings.HasPrefix(ref, "/static/") || strings.HasPrefix(ref, "/assets/") || strings.HasPrefix(ref, "/media/") {
		return ref, true
	}
	if it, ok := s.MediaFind(ref); ok {
		return it.URL, true
	}
	return "", false
}

// roleIconURLs resolves every canonical role to its icon URL using the
// resolution order uploaded (operator) > imported (official site) > bundled
// original SVG fallback. It never returns an empty URL.
func (s *Service) roleIconURLs(st draft.Settings) map[string]string {
	uploaded := parseRoleIconMap(st.RoleIconsJSON)
	imported := parseRoleIconMap(st.RoleIconsImportedJSON)
	out := make(map[string]string, len(roleIconDefs))
	for _, d := range roleIconDefs {
		if ref, ok := uploaded[d.Slug]; ok {
			if u, ok := s.resolveRoleIconRef(ref); ok {
				out[d.Key] = u
				continue
			}
		}
		if ref, ok := imported[d.Slug]; ok {
			if u, ok := s.resolveRoleIconRef(ref); ok {
				out[d.Key] = u
				continue
			}
		}
		out[d.Key] = "/static/role-icons/" + d.Slug + ".svg"
	}
	return out
}

// RoleIconsView lists the picker state for GET /api/role-icons.
func (s *Service) RoleIconsView() map[string]any {
	st := s.Read().Settings
	uploaded := parseRoleIconMap(st.RoleIconsJSON)
	imported := parseRoleIconMap(st.RoleIconsImportedJSON)
	resolved := s.roleIconURLs(st)
	list := make([]RoleIcon, 0, len(roleIconDefs))
	for _, d := range roleIconDefs {
		item := RoleIcon{Key: d.Key, Slug: d.Slug, Kind: d.Kind, Source: "bundled", URL: resolved[d.Key]}
		if ref, ok := uploaded[d.Slug]; ok {
			if u, ok := s.resolveRoleIconRef(ref); ok {
				item.Source = "uploaded"
				item.URL = u
				item.Media = ref
				list = append(list, item)
				continue
			}
		}
		if ref, ok := imported[d.Slug]; ok {
			if u, ok := s.resolveRoleIconRef(ref); ok {
				item.Source = "imported"
				item.URL = u
				item.Media = ref
			}
		}
		list = append(list, item)
	}
	_, rolesItems := s.MediaList("roles", "", "")
	if rolesItems == nil {
		rolesItems = []MediaItem{}
	}
	return map[string]any{
		"roles": list, "folder": "roles", "items": rolesItems,
		"note": "Official MLBB role icons are in-game artwork owned by Moonton; the operator is responsible for usage rights.",
	}
}

// SetRoleIcons saves the operator's role → media id map (PUT /api/role-icons).
// Keys may be canonical names or slugs; an empty value removes the override.
func (s *Service) SetRoleIcons(icons map[string]string) (map[string]any, error) {
	clean := map[string]string{}
	for k, v := range icons {
		slug, ok := roleIconSlug(k)
		if !ok {
			return nil, screenErr("BAD_REQUEST", "unknown role "+k)
		}
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, ok := s.resolveRoleIconRef(v); !ok {
			return nil, screenErr("MEDIA_NOT_FOUND", "role icon "+k+" references unknown media")
		}
		clean[slug] = v
	}
	raw := encodeRoleIconMap(clean)
	if err := s.Do(func(e *draft.Engine) error {
		st := e.State().Settings
		st.RoleIconsJSON = raw
		return e.SetSettings(st)
	}); err != nil {
		return nil, err
	}
	return s.RoleIconsView(), nil
}

// ImportRoleIconPack unpacks a ZIP of role icons (exp.png, jungle.png, …),
// stores each recognized icon in the Media Library "Roles" folder as an icon
// asset (128x128 WebP ≤ 12 KB; SVG sanitized) and saves the mapping.
func (s *Service) ImportRoleIconPack(data []byte) (map[string]any, error) {
	if len(data) == 0 {
		return nil, screenErr("BAD_REQUEST", "empty archive")
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, screenErr("BAD_REQUEST", "invalid ZIP archive")
	}
	added := map[string]string{}
	skipped := []string{}
	pack := map[string]string{}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := path.Base(strings.ReplaceAll(f.Name, "\\", "/"))
		if strings.HasPrefix(base, ".") || strings.HasPrefix(f.Name, "__MACOSX/") {
			continue
		}
		ext := strings.ToLower(path.Ext(base))
		stem := strings.TrimSuffix(base, path.Ext(base))
		slug, ok := roleIconSlug(stem)
		if !ok {
			skipped = append(skipped, base)
			continue
		}
		switch ext {
		case ".png", ".jpg", ".jpeg", ".webp", ".svg":
		default:
			skipped = append(skipped, base)
			continue
		}
		rc, oerr := f.Open()
		if oerr != nil {
			skipped = append(skipped, base)
			continue
		}
		raw, rerr := io.ReadAll(io.LimitReader(rc, 4<<20+1))
		_ = rc.Close()
		if rerr != nil || len(raw) == 0 || len(raw) > 4<<20 {
			skipped = append(skipped, base)
			continue
		}
		key := ""
		for _, d := range roleIconDefs {
			if d.Slug == slug {
				key = d.Key
			}
		}
		if ext == ".svg" {
			san, serr := media.SanitizeSVG(raw)
			if serr != nil {
				skipped = append(skipped, base)
				continue
			}
			raw = san
		}
		it, aerr := s.AddMediaFile("roles", "icon-"+slug+ext, raw, []string{"role-icon", slug})
		if aerr != nil {
			skipped = append(skipped, base)
			continue
		}
		added[key] = it.URL
		pack[slug] = it.ID
	}
	if len(added) == 0 {
		return nil, screenErr("BAD_REQUEST", "no role icons found in the archive (expected exp.png, jungle.png, mid.png, gold.png, roam.png and hero roles)")
	}
	if err := s.Do(func(e *draft.Engine) error {
		st := e.State().Settings
		cur := parseRoleIconMap(st.RoleIconsJSON)
		for slug, id := range pack {
			cur[slug] = id
		}
		st.RoleIconsJSON = encodeRoleIconMap(cur)
		return e.SetSettings(st)
	}); err != nil {
		return nil, err
	}
	view := s.RoleIconsView()
	view["added"] = added
	view["skipped"] = skipped
	return view, nil
}

// discoverRoleIconsFromOfficial downloads role/lane icons discovered in the
// official source response and stores them in the "imported" map. Failures
// are silent: the bundled fallbacks keep working offline.
func (s *Service) discoverRoleIconsFromOfficial(ctx context.Context, cands map[string]string) {
	if len(cands) == 0 {
		return
	}
	imported := map[string]string{}
	for role, rawURL := range cands {
		slug, ok := roleIconSlug(role)
		if !ok || rawURL == "" {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		b, err := s.downloadIconBytes(cctx, rawURL)
		cancel()
		if err != nil || len(b) == 0 {
			continue
		}
		res, err := assets.Optimize(b, assets.KindIcon)
		if err != nil {
			continue
		}
		it, err := s.AddMediaFile("roles", "imported-"+slug+res.Ext, res.Bytes, []string{"role-icon", "imported", slug})
		if err != nil {
			continue
		}
		imported[slug] = it.ID
	}
	if len(imported) == 0 {
		return
	}
	_ = s.Do(func(e *draft.Engine) error {
		st := e.State().Settings
		cur := parseRoleIconMap(st.RoleIconsImportedJSON)
		for slug, id := range imported {
			cur[slug] = id
		}
		st.RoleIconsImportedJSON = encodeRoleIconMap(cur)
		return e.SetSettings(st)
	})
}

// downloadIconBytes fetches an icon URL through the same hygiene client used
// for hero art (SSRF checks, HTTPS, size cap).
func (s *Service) downloadIconBytes(ctx context.Context, rawURL string) ([]byte, error) {
	if s.heroNet != nil {
		resp, err := s.heroNet.Do(ctx, netfetch.Request{
			Method: http.MethodGet, URL: rawURL, MaxByte: 4 << 20,
			AllowPlainHTTP: s.heroNet.NeedsPrivateBypass(),
		})
		if err == nil && resp != nil {
			return resp.Body, nil
		}
		// Fall through to the injected heroHTTP below when it is set.
	}
	if s.heroHTTP != nil {
		return s.heroHTTP(ctx, http.MethodGet, rawURL, nil, nil)
	}
	// No hygiene client available: accept same-origin relative paths only.
	if strings.HasPrefix(rawURL, "/") && !strings.HasPrefix(rawURL, "//") {
		return nil, errors.New("relative icon URL without a base")
	}
	return nil, fmt.Errorf("no downloader configured")
}

// handleRoleIcons implements GET/PUT /api/role-icons.
func (s *Server) handleRoleIcons(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.svc.RoleIconsView())
	case http.MethodPut, http.MethodPost:
		var req struct {
			Icons map[string]string `json:"icons"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		if req.Icons == nil {
			req.Icons = map[string]string{}
		}
		view, err := s.svc.SetRoleIcons(req.Icons)
		if err != nil {
			writeScreenError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "view": view, "roleIcons": s.svc.Read().Settings.RoleIconsJSON})
	}
}

// handleRoleIconPack implements POST /api/role-icons/pack (multipart "file").
func (s *Server) handleRoleIconPack(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 12<<20)
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_MULTIPART", "invalid multipart form")
		return
	}
	defer r.MultipartForm.RemoveAll()
	fh := firstFile(r, "file", "archive")
	if fh == nil {
		writeError(w, http.StatusBadRequest, "FILE_REQUIRED", "ZIP file field is required")
		return
	}
	data, err := readPartFile(fh, 12<<20)
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "ZIP archive is too large")
		return
	}
	view, err := s.svc.ImportRoleIconPack(data)
	if err != nil {
		writeScreenError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "view": view, "roleIcons": s.svc.Read().Settings.RoleIconsJSON})
}
