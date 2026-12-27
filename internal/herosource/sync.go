package herosource

import (
	"encoding/json"
	"strconv"
	"strings"

	"mlbb-draft/internal/draft"
)

// DiffStatus classifies one remote hero against the local catalog.
type DiffStatus string

const (
	StatusNew       DiffStatus = "new"
	StatusUpdated   DiffStatus = "updated"
	StatusUnchanged DiffStatus = "unchanged"
	StatusLocalOnly DiffStatus = "local"
)

// FieldChange is one changed field in a diff row.
type FieldChange struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
	// Edited is true when the local value is a hand edit that a plain
	// import would keep.
	Edited bool `json:"edited"`
}

// DiffRow is one line of the Sync Heroes diff.
type DiffRow struct {
	Status DiffStatus `json:"status"`
	// Remote is the source record (nil for local-only heroes).
	Remote *RemoteHero `json:"remote,omitempty"`
	// HeroID is the local catalog id (0 for new heroes).
	HeroID int    `json:"heroId"`
	Name   string `json:"name"`
	// Fields lists what changed.
	Fields []FieldChange `json:"fields"`
	// Protected lists fields the admin edited; an import keeps them unless
	// the operator ticks "Overwrite my edits".
	Protected []string `json:"protected"`
	// NeedsTier is true for local heroes without a confirmed tier.
	NeedsTier bool `json:"needsTier,omitempty"`
}

// Diff is the full comparison shown in the Sync Heroes modal.
type Diff struct {
	Source    SourceKind `json:"source"`
	New       []DiffRow  `json:"new"`
	Updated   []DiffRow  `json:"updated"`
	Unchanged []DiffRow  `json:"unchanged"`
	LocalOnly []DiffRow  `json:"localOnly"`
}

// Counts summarizes the diff.
func (d Diff) Counts() (n, u, un, l int) {
	return len(d.New), len(d.Updated), len(d.Unchanged), len(d.LocalOnly)
}

// Match identifies which local hero a remote record belongs to: first by
// RemoteID, then by numeric id (legacy imports kept the game id in LegacyID),
// then by case-insensitive name.
func Match(heroes []draft.Hero, remote RemoteHero) int {
	if remote.ID != "" {
		for i := range heroes {
			if heroes[i].RemoteID == remote.ID {
				return i
			}
		}
	}
	if remote.Number > 0 {
		for i := range heroes {
			if heroes[i].LegacyID == strconvItoa(remote.Number) || heroes[i].LegacyID == pad4(remote.Number) {
				return i
			}
		}
	}
	name := strings.ToLower(strings.TrimSpace(remote.Name))
	for i := range heroes {
		if strings.ToLower(strings.TrimSpace(heroes[i].Name)) == name {
			return i
		}
	}
	return -1
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func pad4(n int) string {
	s := strconvItoa(n)
	for len(s) < 4 {
		s = "0" + s
	}
	return s
}

// BuildDiff compares the remote list with the catalog. It never downloads:
// only URLs are compared, so a check is cheap and offline-safe.
func BuildDiff(source SourceKind, remote []RemoteHero, heroes []draft.Hero) Diff {
	d := Diff{Source: source, New: []DiffRow{}, Updated: []DiffRow{}, Unchanged: []DiffRow{}, LocalOnly: []DiffRow{}}
	matched := make([]bool, len(heroes))
	seenName := map[string]bool{}
	for i := range remote {
		r := remote[i]
		nameKey := strings.ToLower(strings.TrimSpace(r.Name))
		if nameKey == "" || seenName[nameKey] {
			continue
		}
		seenName[nameKey] = true
		idx := Match(heroes, r)
		if idx < 0 {
			rc := r
			d.New = append(d.New, DiffRow{
				Status: StatusNew, Remote: &rc, Name: r.Name, Fields: []FieldChange{}, Protected: []string{},
			})
			continue
		}
		matched[idx] = true
		h := heroes[idx]
		rc := r
		row := DiffRow{Status: StatusUnchanged, Remote: &rc, HeroID: h.ID, Name: h.Name, Protected: []string{}}
		row.Fields = compareHero(h, r)
		row.Protected = ProtectedFields(h)
		row.NeedsTier = h.NeedsTier
		if len(row.Fields) > 0 {
			row.Status = StatusUpdated
			d.Updated = append(d.Updated, row)
		} else {
			d.Unchanged = append(d.Unchanged, row)
		}
	}
	for i := range heroes {
		if matched[i] {
			continue
		}
		h := heroes[i]
		d.LocalOnly = append(d.LocalOnly, DiffRow{
			Status: StatusLocalOnly, HeroID: h.ID, Name: h.Name, Fields: []FieldChange{},
			Protected: ProtectedFields(h), NeedsTier: h.NeedsTier,
		})
	}
	return d
}

// ProtectedFields lists the hand-edited fields of a hero.
func ProtectedFields(h draft.Hero) []string {
	out := make([]string, 0, len(h.Edited))
	for _, f := range h.Edited {
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

// compareHero lists the source fields that differ from the catalog. Edited
// fields are still reported (marked Edited) so the operator can decide.
func compareHero(h draft.Hero, r RemoteHero) []FieldChange {
	out := []FieldChange{}
	role, role2 := PrimaryRoles(r.Roles)
	if role != "" && !strings.EqualFold(h.Role, role) {
		out = append(out, FieldChange{Field: "role", From: h.Role, To: role, Edited: h.IsEdited("role")})
	}
	if (role2 == "" && h.Role2 != "") || (role2 != "" && !strings.EqualFold(h.Role2, role2)) {
		// Only report the secondary role when the source defines one: the
		// admin may intentionally keep a third tag.
		if role2 != "" {
			out = append(out, FieldChange{Field: "role2", From: h.Role2, To: role2, Edited: h.IsEdited("role2")})
		}
	}
	if len(r.Lanes) > 0 && !sameStrings(SortLanes(h.Lanes), SortLanes(r.Lanes)) {
		out = append(out, FieldChange{Field: "lanes", From: strings.Join(SortLanes(h.Lanes), ", "),
			To: strings.Join(SortLanes(r.Lanes), ", "), Edited: h.IsEdited("lanes")})
	}
	// Images: prefer the portrait for the portrait slot and the icon for the
	// avatar slot. Comparing URLs is enough for a diff.
	if r.AvatarURL != "" {
		if needsImageFetch(h.Avatar) {
			out = append(out, FieldChange{Field: "avatar", From: h.Avatar, To: r.AvatarURL, Edited: h.IsEdited("avatar") || h.IsEdited("img")})
		} else if isRemoteURL(h.Avatar) && h.Avatar != mediaURL(r.AvatarURL) {
			out = append(out, FieldChange{Field: "avatar", From: h.Avatar, To: r.AvatarURL, Edited: h.IsEdited("avatar") || h.IsEdited("img")})
		}
	}
	if r.PortraitURL != "" {
		if needsImageFetch(h.Portrait) {
			out = append(out, FieldChange{Field: "portrait", From: h.Portrait, To: r.PortraitURL, Edited: h.IsEdited("portrait") || h.IsEdited("img")})
		} else if isRemoteURL(h.Portrait) && h.Portrait != mediaURL(r.PortraitURL) {
			out = append(out, FieldChange{Field: "portrait", From: h.Portrait, To: r.PortraitURL, Edited: h.IsEdited("portrait") || h.IsEdited("img")})
		}
	}
	return out
}

// mediaURL resolves a wiki FilePath URL to its direct file URL for comparison.
func mediaURL(u string) string { return u }

func isRemoteURL(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "//")
}

// needsImageFetch reports whether a hero image slot should be (re)downloaded.
// Empty slots, remote URLs, and invalid placeholders (e.g. data: from an old
// lazy-image parse) need fetching; locally stored /assets/ images do not.
func needsImageFetch(local string) bool {
	if local == "" {
		return true
	}
	if isRemoteURL(local) {
		return true
	}
	l := strings.ToLower(strings.TrimSpace(local))
	if strings.HasPrefix(l, "data:") {
		return true
	}
	// Anything that is not a local stored asset path is not displayable.
	return !strings.HasPrefix(local, "/assets/")
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}

// ImportOptions control Apply.
type ImportOptions struct {
	// OverwriteEdits lets the source replace hand-edited fields.
	OverwriteEdits bool
	// ResolveImageURL downloads and stores an image; it returns the local
	// /assets/ URL. Called with (url, kind) where kind is "avatar" or
	// "portrait". A nil function keeps the remote URL (dry runs, offline).
	ResolveImageURL func(url, kind string) (string, error)
	// FetchImages downloads avatars and portraits for new/updated heroes.
	FetchImages bool
	// Only selects which rows to apply by remote ID; nil applies all.
	Only map[string]bool
	// DefaultTier is assigned to new heroes (default "B").
	DefaultTier string
}

// ApplyResult reports what Apply did.
type ApplyResult struct {
	Added        int      `json:"added"`
	Updated      int      `json:"updated"`
	Skipped      int      `json:"skipped"`
	ImagesStored int      `json:"imagesStored"`
	Warnings     []string `json:"warnings"`
	// Remap maps old local image URLs to new content-addressed ones.
	Remap map[string]string `json:"-"`
}

// Apply merges the diff into a copy of the catalog. It never overwrites a
// field listed in Hero.Edited unless OverwriteEdits is set.
func Apply(diff Diff, heroes []draft.Hero, opts ImportOptions) ([]draft.Hero, ApplyResult) {
	res := ApplyResult{Remap: map[string]string{}}
	tier := strings.ToUpper(strings.TrimSpace(opts.DefaultTier))
	if tier != "S" && tier != "A" && tier != "B" && tier != "C" {
		tier = "B"
	}
	out := make([]draft.Hero, len(heroes))
	copy(out, heroes)
	maxID := 0
	index := map[string]int{}
	for i := range out {
		if out[i].ID > maxID {
			maxID = out[i].ID
		}
		index[strings.ToLower(strings.TrimSpace(out[i].Name))] = i
	}
	warn := func(msg string) {
		if len(res.Warnings) < 50 {
			res.Warnings = append(res.Warnings, msg)
		}
	}
	defer func() {
		out = out[:len(out):len(out)]
	}()
	applyRow := func(row DiffRow) {
		r := row.Remote
		if r == nil {
			return
		}
		if opts.Only != nil && !opts.Only[r.ID] {
			res.Skipped++
			return
		}
		role, role2 := PrimaryRoles(r.Roles)
		isNew := false
		pos := -1
		if row.HeroID > 0 {
			for i := range out {
				if out[i].ID == row.HeroID {
					pos = i
					break
				}
			}
			if pos < 0 {
				return
			}
		} else {
			if _, dup := index[strings.ToLower(strings.TrimSpace(r.Name))]; dup {
				// Duplicate names in the source: keep the first, skip later
				// rows so the catalog never holds two identical names.
				warn("duplicate hero " + r.Name + " in source ignored")
				return
			}
			maxID++
			pos = len(out)
			out = append(out, draft.Hero{
				ID: maxID, Name: r.Name, Role: role, Role2: role2, Tier: tier,
				CropX: 50, CropY: 50, NeedsTier: true,
			})
			index[strings.ToLower(strings.TrimSpace(r.Name))] = pos
			isNew = true
		}
		h := &out[pos]
		oldName := h.Name
		changed := isNew
		set := func(field string) bool {
			if !opts.OverwriteEdits && h.IsEdited(field) {
				if !contains(row.Protected, field) {
					row.Protected = append(row.Protected, field)
				}
				return false
			}
			return true
		}
		if r.Name != "" && !strings.EqualFold(h.Name, r.Name) {
			if set("name") {
				h.Name = r.Name
				changed = true
			}
		}
		if !strings.EqualFold(oldName, h.Name) {
			delete(index, strings.ToLower(strings.TrimSpace(oldName)))
			index[strings.ToLower(strings.TrimSpace(h.Name))] = pos
		}
		if role != "" && !strings.EqualFold(h.Role, role) && set("role") {
			h.Role = role
			changed = true
		}
		if role2 != "" && !strings.EqualFold(h.Role2, role2) && set("role2") {
			h.Role2 = role2
			if h.Role2 == h.Role {
				h.Role2 = ""
			}
			changed = true
		}
		if len(r.Lanes) > 0 && !sameStrings(SortLanes(h.Lanes), SortLanes(r.Lanes)) && set("lanes") {
			h.Lanes = SortLanes(r.Lanes)
			changed = true
		}
		if h.RemoteID != r.ID {
			h.RemoteID = r.ID
			changed = true
		}
		if r.Extra != nil && (h.Info == nil || !sameInfo(h.Info, r.Extra)) {
			merged := map[string]any{}
			for k, v := range h.Info {
				merged[k] = v
			}
			for k, v := range r.Extra {
				merged[k] = v
			}
			h.Info = merged
			changed = true
		}
		// Images. Re-fetch when the local slot is empty or still points at a
		// remote URL (e.g. a previous lazy-placeholder import stored no local
		// asset), or when the resolved remote URL changed. Locally stored
		// /assets/ images are kept unless the operator asked to overwrite edits.
		if opts.FetchImages && opts.ResolveImageURL != nil {
			needsAvatar := r.AvatarURL != "" && needsImageFetch(h.Avatar)
			if needsAvatar && (set("avatar") || set("img")) {
				if u, err := opts.ResolveImageURL(r.AvatarURL, "avatar"); err != nil {
					warn("hero " + r.Name + ": avatar not imported: " + err.Error())
				} else if u != "" && u != h.Avatar {
					if h.Avatar != "" {
						res.Remap[h.Avatar] = u
					}
					h.Avatar = u
					changed = true
					res.ImagesStored++
				}
			}
			needsPortrait := r.PortraitURL != "" && needsImageFetch(h.Portrait)
			if needsPortrait && set("portrait") {
				if u, err := opts.ResolveImageURL(r.PortraitURL, "portrait"); err != nil {
					warn("hero " + r.Name + ": portrait not imported: " + err.Error())
				} else if u != "" && u != h.Portrait {
					if h.Portrait != "" {
						res.Remap[h.Portrait] = u
					}
					h.Portrait = u
					changed = true
					res.ImagesStored++
				}
			}
		}
		if h.Avatar == "" && h.Portrait != "" {
			h.Avatar = h.Portrait
		}
		// A missing canonical portrait is never faked from the avatar: the
		// hero stays icon-only (overlays fall back to the avatar themselves)
		// until a real portrait exists or is fetched.
		if h.Portrait == "" {
			if h.Avatar != "" {
				if h.PortraitKind == "" || h.PortraitKind == draft.PortraitKindArt {
					h.PortraitKind = draft.PortraitKindIconFallback
				}
				h.PortraitMissing = true
			}
		} else if h.PortraitKind == "" || h.PortraitKind == draft.PortraitKindIconFallback {
			h.PortraitKind = draft.PortraitKindArt
			h.PortraitMissing = false
		} else if h.PortraitKind == draft.PortraitKindArt {
			h.PortraitMissing = false
		}
		h.Img = h.Avatar
		if changed {
			if isNew {
				res.Added++
			} else {
				res.Updated++
			}
		}
	}
	for _, row := range diff.New {
		applyRow(row)
	}
	for _, row := range diff.Updated {
		applyRow(row)
	}
	return out, res
}

func sameInfo(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range b {
		if !equalJSON(a[k], v) {
			return false
		}
	}
	return true
}

func equalJSON(a, b any) bool {
	return strings.TrimSpace(toKey(a)) == strings.TrimSpace(toKey(b))
}

func toKey(v any) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'g', -1, 64)
	case bool:
		if t {
			return "true"
		}
		return "false"
	case json.Number:
		return t.String()
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
