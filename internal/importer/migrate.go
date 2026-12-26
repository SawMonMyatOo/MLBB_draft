// Package importer migrates the legacy Node draft-state.json into the Go
// data directory and imports or refreshes hero rosters with local portraits.
package importer

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"mlbb-draft/internal/assets"
	"mlbb-draft/internal/draft"
	"mlbb-draft/seed"
)

type Summary struct {
	Heroes          int
	Spells          int
	AssetSaves      int
	AssetBytes      int
	Sequence        int
	UnresolvedSlots int
	Warnings        []string
}

func (s *Summary) warn(format string, args ...any) {
	if len(s.Warnings) < 50 {
		s.Warnings = append(s.Warnings, fmt.Sprintf(format, args...))
	}
}

type legacyHero struct {
	ID    json.RawMessage `json:"id"`
	Name  string          `json:"name"`
	Role  string          `json:"role"`
	Role2 string          `json:"role2"`
	Tier  string          `json:"tier"`
	Img   string          `json:"img"`
	CropX float64         `json:"cropX"`
	CropY float64         `json:"cropY"`
}

type legacySpell struct {
	ID   json.RawMessage `json:"id"`
	Name string          `json:"name"`
	Img  string          `json:"img"`
}

type legacyPlayer struct {
	Name  string `json:"name"`
	Role  string `json:"role"`
	Img   string `json:"img"`
	Spell string `json:"spell"`
}

type legacyTeam struct {
	Name    string         `json:"name"`
	Code    string         `json:"code"`
	Logo    string         `json:"logo"`
	Score   int            `json:"score"`
	Players []legacyPlayer `json:"players"`
}

type legacyDraft struct {
	Status  string                       `json:"status"`
	Step    int                          `json:"step"`
	Bans    map[string][]json.RawMessage `json:"bans"`
	Picks   map[string][]json.RawMessage `json:"picks"`
	History []json.RawMessage            `json:"history"`
}

type legacySettings struct {
	BanTimer        *int    `json:"banTimer"`
	PickTimer       *int    `json:"pickTimer"`
	SwapTimer       *int    `json:"swapTimer"`
	PrepTimer       *int    `json:"prepTimer"`
	OvertimeTimer   *int    `json:"overtimeTimer"`
	AutoAdvance     *bool   `json:"autoAdvance"`
	SoundAlerts     *bool   `json:"soundAlerts"`
	WarnAt10        *bool   `json:"warnAt10"`
	CritAt5         *bool   `json:"critAt5"`
	OnTimeout       *string `json:"onTimeout"`
	ShowPlayerNames *bool   `json:"showPlayerNames"`
	ShowHeroRoles   *bool   `json:"showHeroRoles"`
	ShowTeamLogos   *bool   `json:"showTeamLogos"`
	ShowScores      *bool   `json:"showScores"`
	ShowHexBg       *bool   `json:"showHexBg"`
	ShowDraftOrder  *bool   `json:"showDraftOrder"`
	HeroSortOrder   *string `json:"heroSortOrder"`
}

type legacyTournament struct {
	Name   string `json:"name"`
	Stage  string `json:"stage"`
	Match  string `json:"match"`
	BestOf int    `json:"bestOf"`
	Date   string `json:"date"`
}

type migrator struct {
	assets      *assets.Store
	summary     *Summary
	heroByName  map[string]draft.Hero
	heroByOldID map[string]int
	seedByLower map[string]draft.Hero
	nextHeroID  int
	spellByKey  map[string]string
	spells      []draft.Spell
	spellSeen   map[string]bool
	rawBlue     legacyTeam
	rawRed      legacyTeam
	hasBlue     bool
	hasRed      bool
	rawDraft    legacyDraft
	hasDraft    bool
	rawSeq      []draft.Step
	hasSeq      bool
	rawSettings legacySettings
	hasSettings bool
	rawTour     legacyTournament
	hasTour     bool
	currentSec  int
	timerMaxSec int
	lastUpdated int64
}

// Migrate streams the old 32 MB file and writes state.json, heroes.json,
// spells.json and content-addressed assets into the destination directory.
func Migrate(from, to string, out io.Writer) (*Summary, error) {
	f, err := os.Open(from)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	abs, err := filepath.Abs(to)
	if err != nil {
		return nil, err
	}
	assetsDir := filepath.Join(abs, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		return nil, err
	}
	seedHeroes := seed.Heroes()
	m := &migrator{
		assets:      assets.New(assetsDir, assets.DefaultMaxBytes),
		summary:     &Summary{},
		heroByName:  map[string]draft.Hero{},
		heroByOldID: map[string]int{},
		seedByLower: map[string]draft.Hero{},
		spellByKey:  map[string]string{},
		spellSeen:   map[string]bool{},
	}
	for _, h := range seedHeroes {
		m.seedByLower[strings.ToLower(h.Name)] = h
		if h.ID > m.nextHeroID {
			m.nextHeroID = h.ID
		}
	}
	m.nextHeroID++

	if err := m.decode(json.NewDecoder(bufio.NewReaderSize(f, 1<<20))); err != nil {
		return nil, fmt.Errorf("decode %s: %w", from, err)
	}

	// Fill in seed heroes that the old file did not contain.
	for _, h := range seedHeroes {
		if _, ok := m.heroByName[strings.ToLower(h.Name)]; !ok {
			if h.CropX == 0 && h.CropY == 0 {
				h.CropX, h.CropY = 50, 50
			}
			h.Img = ""
			m.heroByName[strings.ToLower(h.Name)] = h
		}
	}
	heroes := make([]draft.Hero, 0, len(m.heroByName))
	for _, h := range m.heroByName {
		heroes = append(heroes, h)
	}
	sort.Slice(heroes, func(i, j int) bool { return heroes[i].ID < heroes[j].ID })

	// Complete the spell catalog with defaults in their canonical order.
	for _, sp := range seed.Spells() {
		if !m.spellSeen[sp.ID] {
			m.spells = append(m.spells, sp)
			m.spellSeen[sp.ID] = true
		}
	}

	settings := defaultSettingsFromSeed()
	m.applySettings(&settings)

	// Legacy flat draftSequence steps are merged into turns.
	sequence := draft.TurnsFromSteps(m.rawSeq)
	if !m.hasSeq || draft.ValidateSequence(sequence) != nil {
		if m.hasSeq {
			m.summary.warn("legacy draftSequence was invalid; using ranked preset")
		}
		sequence = draft.RankedPreset()
	}
	expanded := draft.ExpandTurns(sequence)

	blue := m.buildTeam(seed.DefaultTeam(draft.SideBlue, "BLUE TEAM", "BLU"), m.rawBlue, m.hasBlue)
	red := m.buildTeam(seed.DefaultTeam(draft.SideRed, "RED TEAM", "RED"), m.rawRed, m.hasRed)
	d := m.buildDraft(sequence, expanded.Steps, blue, red, settings)
	tour := m.buildTournament()

	updated := m.lastUpdated
	if updated <= 0 {
		updated = time.Now().UnixMilli()
	}
	state := draft.State{
		Revision:   1,
		Sequence:   sequence,
		Blue:       blue,
		Red:        red,
		Draft:      d,
		Settings:   settings,
		Tournament: tour,
		UpdatedAt:  updated,
	}

	if err := writeJSONFile(filepath.Join(abs, "state.json"), state); err != nil {
		return nil, err
	}
	if err := writeJSONFile(filepath.Join(abs, "heroes.json"), heroes); err != nil {
		return nil, err
	}
	if err := writeJSONFile(filepath.Join(abs, "spells.json"), m.spells); err != nil {
		return nil, err
	}
	m.summary.Heroes = len(heroes)
	m.summary.Spells = len(m.spells)
	m.summary.Sequence = len(expanded.Steps)

	if out != nil {
		fmt.Fprintf(out, "migrated %s -> %s\n", from, abs)
		fmt.Fprintf(out, "  heroes: %d (ids %d..%d)\n", len(heroes), heroes[0].ID, heroes[len(heroes)-1].ID)
		fmt.Fprintf(out, "  spells: %d\n", len(m.spells))
		fmt.Fprintf(out, "  sequence: %d turns / %d steps, status: %s\n", len(sequence), len(expanded.Steps), d.Status)
		fmt.Fprintf(out, "  images decoded: %d (%d bytes decoded)\n", m.summary.AssetSaves, m.summary.AssetBytes)
		if m.summary.UnresolvedSlots > 0 {
			fmt.Fprintf(out, "  unresolved draft slots: %d\n", m.summary.UnresolvedSlots)
		}
		for _, w := range m.summary.Warnings {
			fmt.Fprintf(out, "  warning: %s\n", w)
		}
	}
	return m.summary, nil
}

func (m *migrator) decode(dec *json.Decoder) error {
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return errors.New("top-level value is not an object")
	}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := kt.(string)
		switch key {
		case "heroes":
			if err := decodeArray(dec, func() error {
				var lh legacyHero
				if err := dec.Decode(&lh); err != nil {
					return err
				}
				return m.addHero(lh)
			}); err != nil {
				return fmt.Errorf("heroes: %w", err)
			}
		case "spellPool":
			if err := decodeArray(dec, func() error {
				var ls legacySpell
				if err := dec.Decode(&ls); err != nil {
					return err
				}
				m.addSpell(ls)
				return nil
			}); err != nil {
				return fmt.Errorf("spellPool: %w", err)
			}
		case "draftSequence":
			if err := dec.Decode(&m.rawSeq); err != nil {
				return fmt.Errorf("draftSequence: %w", err)
			}
			m.hasSeq = true
		case "blueTeam":
			if err := dec.Decode(&m.rawBlue); err != nil {
				return fmt.Errorf("blueTeam: %w", err)
			}
			m.hasBlue = true
		case "redTeam":
			if err := dec.Decode(&m.rawRed); err != nil {
				return fmt.Errorf("redTeam: %w", err)
			}
			m.hasRed = true
		case "draft":
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return fmt.Errorf("draft: %w", err)
			}
			if len(raw) > 0 && string(raw) != "null" {
				if err := json.Unmarshal(raw, &m.rawDraft); err != nil {
					return fmt.Errorf("draft: %w", err)
				}
				m.hasDraft = true
			}
		case "settings":
			if err := dec.Decode(&m.rawSettings); err != nil {
				return fmt.Errorf("settings: %w", err)
			}
			m.hasSettings = true
		case "tournament":
			if err := dec.Decode(&m.rawTour); err != nil {
				return fmt.Errorf("tournament: %w", err)
			}
			m.hasTour = true
		case "currentTimer", "timerMax":
			var n json.Number
			if err := dec.Decode(&n); err == nil {
				v, _ := strconv.Atoi(n.String())
				if key == "currentTimer" {
					m.currentSec = v
				} else {
					m.timerMaxSec = v
				}
			}
		case "lastUpdatedAt":
			var n json.Number
			if err := dec.Decode(&n); err == nil {
				if v, err := strconv.ParseInt(n.String(), 10, 64); err == nil {
					m.lastUpdated = v
				}
			}
		default:
			if err := skipValue(dec); err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
		}
	}
	_, err = dec.Token() // closing '}'
	return err
}

func decodeArray(dec *json.Decoder, fn func() error) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return errors.New("expected array")
	}
	for dec.More() {
		if err := fn(); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

// skipValue consumes one JSON value token by token without retaining it.
func skipValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := tok.(json.Delim)
	if !ok || (d != '{' && d != '[') {
		return nil
	}
	depth := 1
	for depth > 0 {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		if dd, ok := t.(json.Delim); ok {
			if dd == '{' || dd == '[' {
				depth++
			} else {
				depth--
			}
		}
	}
	return nil
}

var validRoles = map[string]bool{
	"Fighter": true, "Mage": true, "Marksman": true,
	"Assassin": true, "Tank": true, "Support": true,
}

func (m *migrator) addHero(lh legacyHero) error {
	name := strings.TrimSpace(lh.Name)
	if name == "" {
		m.summary.warn("skipped hero with empty name")
		return nil
	}
	oldID := rawIDString(lh.ID)
	lower := strings.ToLower(name)
	h, known := m.seedByLower[lower]
	if !known {
		// Prefer an existing entry if the file repeats a hero name.
		if existing, ok := m.heroByName[lower]; ok {
			newID := existing.ID
			h = existing
			h.ID = newID
		} else {
			h = draft.Hero{ID: m.nextHeroID}
			m.nextHeroID++
			m.summary.warn("hero %q not in seed; assigned id %d (legacy %s)", name, h.ID, oldID)
		}
	}
	h.Name = name
	role := strings.TrimSpace(lh.Role)
	if !validRoles[role] {
		m.summary.warn("hero %q had invalid role %q; using Fighter", name, lh.Role)
		role = "Fighter"
	}
	h.Role = role
	role2 := strings.TrimSpace(lh.Role2)
	if strings.EqualFold(role2, "undefined") || strings.EqualFold(role2, "null") || role2 == role || !validRoles[role2] {
		role2 = ""
	}
	h.Role2 = role2
	if lh.Tier == "S" || lh.Tier == "A" || lh.Tier == "B" || lh.Tier == "C" {
		h.Tier = lh.Tier
	} else if h.Tier == "" {
		h.Tier = "C"
	}
	h.LegacyID = oldID
	h.CropX = clampFloat(lh.CropX, 0, 100)
	h.CropY = clampFloat(lh.CropY, 0, 100)
	if lh.Img != "" {
		// Legacy heroes stored a single icon in img. Migrate it to the
		// avatar slot and leave the portrait empty + missing so overlays
		// use the avatar fallback and Fetch portraits can fill in art.
		if url := m.image(lh.Img, assets.KindHeroAvatar, "hero "+name); url != "" {
			h.Avatar = url
			h.Img = url
		}
		// A legacy img was a small icon, never full portrait art: clear any
		// seed portrait so the overlay uses the avatar fallback and marks the
		// art as missing until Fetch portraits fills it.
		h.Portrait = ""
	}
	if h.Portrait == "" {
		h.PortraitKind = draft.PortraitKindIconFallback
		h.PortraitMissing = true
	}
	m.heroByName[lower] = h
	if oldID != "" {
		m.heroByOldID[oldID] = h.ID
		m.heroByOldID[legacyIDKey(oldID)] = h.ID
	}
	return nil
}

func (m *migrator) addSpell(ls legacySpell) {
	oldID := rawIDString(ls.ID)
	name := strings.TrimSpace(ls.Name)
	if name == "" {
		name = oldID
	}
	if name == "" {
		return
	}
	var sp draft.Spell
	if def, ok := seedBySpellName(strings.ToLower(name)); ok {
		sp = def
	} else {
		base := slugify(name)
		id := base
		for n := 2; m.spellSeen[id]; n++ {
			id = fmt.Sprintf("%s-%d", base, n)
		}
		sp = draft.Spell{ID: id, Name: name}
	}
	url := ""
	if ls.Img != "" {
		url = m.image(ls.Img, assets.KindSpellIcon, "spell "+name)
	}
	if !m.spellSeen[sp.ID] {
		if url != "" {
			sp.Img = url
		}
		m.spells = append(m.spells, sp)
		m.spellSeen[sp.ID] = true
	} else if url != "" {
		for i := range m.spells {
			if m.spells[i].ID == sp.ID && m.spells[i].Img == "" {
				m.spells[i].Img = url
			}
		}
	}
	if oldID != "" {
		m.spellByKey[strings.ToLower(oldID)] = sp.ID
	}
	m.spellByKey[strings.ToLower(name)] = sp.ID
}

func seedBySpellName(lower string) (draft.Spell, bool) {
	for _, sp := range seed.Spells() {
		if strings.ToLower(sp.Name) == lower {
			return sp, true
		}
	}
	return draft.Spell{}, false
}

// image decodes a data URI into a content-addressed file. Non-data URLs are
// kept as-is (migration is offline); no data URI ever reaches state.json.
func (m *migrator) image(raw string, kind assets.Kind, label string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.HasPrefix(raw, "data:") {
		return raw
	}
	b, ok := decodeDataImage(raw)
	if !ok {
		m.summary.warn("%s: unsupported data URI", label)
		return ""
	}
	url, err := m.assets.SaveBytes(b, kind)
	if err != nil {
		m.summary.warn("%s: %v", label, err)
		return ""
	}
	m.summary.AssetSaves++
	m.summary.AssetBytes += len(b)
	return url
}

func decodeDataImage(s string) ([]byte, bool) {
	if !strings.HasPrefix(s, "data:image/") {
		return nil, false
	}
	comma := strings.IndexByte(s, ',')
	if comma < 0 {
		return nil, false
	}
	meta := strings.ToLower(s[5:comma])
	if !strings.Contains(meta, ";base64") {
		return nil, false
	}
	payload := s[comma+1:]
	if b, err := base64.StdEncoding.DecodeString(payload); err == nil {
		return b, true
	}
	if b, err := base64.RawStdEncoding.DecodeString(strings.TrimSpace(payload)); err == nil {
		return b, true
	}
	return nil, false
}

func (m *migrator) buildTeam(def draft.Team, lt legacyTeam, present bool) draft.Team {
	t := def
	if !present {
		return t
	}
	if strings.TrimSpace(lt.Name) != "" {
		t.Name = strings.TrimSpace(lt.Name)
	}
	if code := strings.TrimSpace(lt.Code); code != "" {
		r := []rune(code)
		if len(r) > 4 {
			r = r[:4]
		}
		t.Code = string(r)
	}
	t.Score = lt.Score
	if lt.Logo != "" {
		t.Logo = m.image(lt.Logo, assets.KindTeamLogo, "team logo")
	}
	for i := 0; i < 5 && i < len(lt.Players); i++ {
		p := t.Players[i]
		lp := lt.Players[i]
		if strings.TrimSpace(lp.Name) != "" {
			p.Name = strings.TrimSpace(lp.Name)
		}
		if role := strings.TrimSpace(lp.Role); role != "" && role != "undefined" {
			p.Role = role
		}
		if lp.Img != "" {
			p.Img = m.image(lp.Img, assets.KindPlayerPhoto, fmt.Sprintf("player %s/%d", t.Name, i+1))
		}
		p.Spell = m.resolveSpell(lp.Spell)
		t.Players[i] = p
	}
	return t
}

func (m *migrator) resolveSpell(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if id, ok := m.spellByKey[strings.ToLower(raw)]; ok {
		return id
	}
	return ""
}

func (m *migrator) buildDraft(turns []draft.Turn, seq []draft.Step, blue, red draft.Team, settings draft.Settings) draft.Draft {
	d := draft.Draft{
		Status:  draft.StatusIdle,
		Step:    -1,
		Bans:    map[string][]draft.Lock{draft.SideBlue: {}, draft.SideRed: {}},
		Picks:   map[string][]draft.Lock{draft.SideBlue: {}, draft.SideRed: {}},
		History: []draft.HistoryEntry{},
		Timer:   draft.TimerState{Phase: "idle"},
		OT:      map[string]int64{},
	}
	if !m.hasDraft {
		d.RecomputeDerived(turns)
		return d
	}
	ld := m.rawDraft
	d.Bans[draft.SideBlue] = m.convertLocks(ld.Bans[draft.SideBlue], draft.ActionBan, blue)
	d.Bans[draft.SideRed] = m.convertLocks(ld.Bans[draft.SideRed], draft.ActionBan, red)
	d.Picks[draft.SideBlue] = m.convertLocks(ld.Picks[draft.SideBlue], draft.ActionPick, blue)
	d.Picks[draft.SideRed] = m.convertLocks(ld.Picks[draft.SideRed], draft.ActionPick, red)
	ex := draft.ExpandTurns(turns)

	var status string
	switch strings.ToLower(strings.TrimSpace(ld.Status)) {
	case "running", "live":
		status = draft.StatusPaused // restart recovery: running becomes paused
	case "paused":
		status = draft.StatusPaused
	case "done", "complete", "completed", "finished":
		status = draft.StatusDone
	default:
		status = draft.StatusIdle
	}
	if status == draft.StatusIdle {
		d.RecomputeDerived(turns)
		return d
	}
	d.Status = status
	step := ld.Step
	if step < -1 {
		step = -1
	}
	if step > len(seq) {
		step = len(seq)
	}
	d.Step = step
	if status == draft.StatusDone {
		d.Step = len(seq)
		d.Timer = draft.TimerState{Phase: "complete"}
		d.RecomputeDerived(turns)
		return d
	}
	phase := "prep"
	var dur int64
	if step >= 0 && step < len(seq) {
		ti := ex.TurnOf[step]
		phase = seq[step].Action
		dur = draft.TurnDurationMs(settings, turns[ti])
	} else if step >= len(seq) {
		d.Status = draft.StatusDone
		d.Step = len(seq)
		d.Timer = draft.TimerState{Phase: "complete"}
		d.RecomputeDerived(turns)
		return d
	} else {
		dur = int64(settings.PrepTimer) * 1000
	}
	rem := int64(m.currentSec) * 1000
	if rem <= 0 {
		rem = int64(m.timerMaxSec) * 1000
	}
	if rem <= 0 {
		rem = dur
	}
	if dur <= 0 {
		dur = rem
	}
	d.Timer = draft.TimerState{Phase: phase, DurationMs: dur, RemainingMs: rem}
	if settings.OvertimeTimer > 0 {
		ot := int64(settings.OvertimeTimer) * 1000
		d.OT = map[string]int64{draft.SideBlue: ot, draft.SideRed: ot}
	}
	d.RecomputeDerived(turns)
	return d
}

// convertLocks maps a legacy per-side slot array to Lock records: array index
// i is slot i+1; picks get playerIndex=i and that player's default spell.
func (m *migrator) convertLocks(raw []json.RawMessage, action string, team draft.Team) []draft.Lock {
	out := make([]draft.Lock, 0, len(raw))
	for i, r := range raw {
		if i >= 5 {
			break
		}
		lock := draft.Lock{Slot: i + 1, PlayerIndex: -1}
		if action == draft.ActionPick {
			lock.PlayerIndex = i
			lock.SpellID = team.Players[i].Spell
		}
		if parseLegacySlot(r) {
			lock.PlayerIndex = -1
			lock.SpellID = ""
			lock.Skipped = true
			out = append(out, lock)
			continue
		}
		idStr := rawIDString(r)
		id, ok := m.lookupHeroID(idStr)
		if !ok {
			m.summary.UnresolvedSlots++
			m.summary.warn("unresolved draft hero id %q; slot marked skipped", idStr)
			lock.PlayerIndex = -1
			lock.SpellID = ""
			lock.Skipped = true
			out = append(out, lock)
			continue
		}
		lock.HeroID = id
		out = append(out, lock)
	}
	return out
}

func parseLegacySlot(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return true
	}
	if s[0] == '{' {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err == nil {
			if v, ok := obj["skipped"]; ok && strings.TrimSpace(string(v)) == "true" {
				return true
			}
			for _, k := range []string{"heroId", "heroID", "heroid", "id"} {
				if v, ok := obj[k]; ok {
					return rawIDString(v) == ""
				}
			}
		}
		return true
	}
	if s[0] == '"' || (s[0] >= '0' && s[0] <= '9') {
		return false
	}
	return true
}

func (m *migrator) lookupHeroID(old string) (int, bool) {
	old = strings.TrimSpace(old)
	if old == "" {
		return 0, false
	}
	if id, ok := m.heroByOldID[old]; ok {
		return id, true
	}
	if id, ok := m.heroByOldID[legacyIDKey(old)]; ok {
		return id, true
	}
	return 0, false
}

func (m *migrator) applySettings(s *draft.Settings) {
	ls := m.rawSettings
	if !m.hasSettings {
		return
	}
	setInt := func(dst *int, src *int, min, max int) {
		if src == nil {
			return
		}
		v := *src
		if v < min {
			v = min
		}
		if v > max {
			v = max
		}
		*dst = v
	}
	setInt(&s.BanTimer, ls.BanTimer, 0, 86400)
	setInt(&s.PickTimer, ls.PickTimer, 0, 86400)
	setInt(&s.SwapTimer, ls.SwapTimer, 0, 86400)
	setInt(&s.PrepTimer, ls.PrepTimer, 0, 86400)
	setInt(&s.OvertimeTimer, ls.OvertimeTimer, 0, 86400)
	setBool := func(dst *bool, src *bool) {
		if src != nil {
			*dst = *src
		}
	}
	setBool(&s.AutoAdvance, ls.AutoAdvance)
	setBool(&s.SoundAlerts, ls.SoundAlerts)
	setBool(&s.WarnAt10, ls.WarnAt10)
	setBool(&s.CritAt5, ls.CritAt5)
	setBool(&s.ShowPlayerNames, ls.ShowPlayerNames)
	setBool(&s.ShowHeroRoles, ls.ShowHeroRoles)
	setBool(&s.ShowTeamLogos, ls.ShowTeamLogos)
	setBool(&s.ShowScores, ls.ShowScores)
	setBool(&s.ShowHexBg, ls.ShowHexBg)
	setBool(&s.ShowDraftOrder, ls.ShowDraftOrder)
	if ls.OnTimeout != nil && (*ls.OnTimeout == "skip" || *ls.OnTimeout == "random") {
		s.OnTimeout = *ls.OnTimeout
	}
	if ls.HeroSortOrder != nil && (*ls.HeroSortOrder == "id" || *ls.HeroSortOrder == "alpha") {
		s.HeroSortOrder = *ls.HeroSortOrder
	}
}

func defaultSettingsFromSeed() draft.Settings {
	return seed.DefaultState().Settings
}

func (m *migrator) buildTournament() draft.Tournament {
	t := seed.DefaultState().Tournament
	if !m.hasTour {
		return t
	}
	lt := m.rawTour
	if strings.TrimSpace(lt.Name) != "" {
		t.Name = strings.TrimSpace(lt.Name)
	}
	if strings.TrimSpace(lt.Stage) != "" {
		t.Stage = strings.TrimSpace(lt.Stage)
	}
	if strings.TrimSpace(lt.Match) != "" {
		t.Match = strings.TrimSpace(lt.Match)
	}
	if lt.BestOf == 1 || lt.BestOf == 3 || lt.BestOf == 5 || lt.BestOf == 7 {
		t.BestOf = lt.BestOf
	}
	t.Date = strings.TrimSpace(lt.Date)
	return t
}

func timerMs(s draft.Settings, action string) int64 {
	switch action {
	case draft.ActionBan:
		return int64(s.BanTimer) * 1000
	case draft.ActionPick:
		return int64(s.PickTimer) * 1000
	case draft.ActionSwap:
		return int64(s.SwapTimer) * 1000
	default:
		return 0
	}
}

func rawIDString(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	if s[0] == '"' {
		var v string
		if err := json.Unmarshal(raw, &v); err == nil {
			return strings.TrimSpace(v)
		}
		return ""
	}
	if s[0] == '{' {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err == nil {
			for _, k := range []string{"heroId", "heroID", "heroid", "id"} {
				if v, ok := obj[k]; ok {
					return rawIDString(v)
				}
			}
		}
		return ""
	}
	return s
}

func legacyIDKey(s string) string {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return strconv.Itoa(n)
	}
	return strings.TrimSpace(s)
}

func clampFloat(v, min, max float64) float64 {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func slugify(name string) string {
	var b strings.Builder
	lastDash := true
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if isAlnum {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "spell"
	}
	return out
}

func writeJSONFile(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
