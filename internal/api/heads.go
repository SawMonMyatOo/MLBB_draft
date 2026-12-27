package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"mlbb-draft/internal/draft"
	"mlbb-draft/internal/sse"
)

// HeadsVisible is the on-air visibility of the two player-head columns.
type HeadsVisible struct {
	Blue bool `json:"blue"`
	Red  bool `json:"red"`
}

// HeadsState is persisted in frame.json (state.frame.heads).
type HeadsState struct {
	Seq       int64                    `json:"seq"`
	Visible   HeadsVisible             `json:"visible"`
	LineupRev int64                    `json:"lineupRev"` // bumps on any change that affects a row order
	HideAt    int64                    `json:"hideAt,omitempty"`
	Resolved  map[string][]ResolvedRow `json:"resolved,omitempty"` // per-side: blue/red rows with player index, name, head URL
}

// ResolvedRow is one row from the server-resolved lineup, used by /frame and the
// admin preview as the single source of truth for head image rendering.
type ResolvedRow struct {
	Row       int    `json:"row"`              // 0-based position on canvas
	PlayerIdx int    `json:"playerIdx"`        // index into the team's players array
	Name      string `json:"name"`             // player name (for reference)
	HeadURL   string `json:"headUrl"`          // /assets/... URL of the head cutout (or silhouette fallback)
	HeroID    *int   `json:"heroId,omitempty"` // drafted hero id, if any
	Role      string `json:"role,omitempty"`   // player role
}

// headsPayloadLocked now includes lineupRev and resolved rows.
func (s *Service) headsPayloadLocked(now time.Time) map[string]any {
	h := s.frame.Heads
	if h.HideAt > 0 && now.UnixMilli() >= h.HideAt {
		h.Visible = HeadsVisible{}
		h.HideAt = 0
	}
	rv := s.resolveHeadRows(now)
	return map[string]any{
		"seq":       h.Seq,
		"visible":   h.Visible,
		"lineupRev": h.LineupRev,
		"resolved":  rv,
		"hideAt":    h.HideAt,
		"instant":   true,
	}
}

// resolveHeadRows computes the final rows for each side from the stored lineup,
// the team's current players, and their head assets. This is the single source
// of truth: both /frame and the admin preview render ONLY from this data.
func (s *Service) resolveHeadRows(now time.Time) map[string][]ResolvedRow {
	st := s.eng.State()
	out := map[string][]ResolvedRow{}
	for _, side := range []string{draft.SideBlue, draft.SideRed} {
		l := draft.CurrentLineup(st, side)
		eff := draft.EffectiveOrderFor(st, side, l)
		team := st.Blue
		if side == draft.SideRed {
			team = st.Red
		}
		players := team.Players

		rows := make([]ResolvedRow, 0, 5)
		for row := 0; row < 5; row++ {
			pi := eff[row] // player index at this row
			if pi >= 0 && pi < 5 {
				p := players[pi]
				var heroID *int
				for _, pick := range st.Draft.Picks[side] {
					if pick.PlayerIndex == pi && pick.HeroID != 0 {
						id := pick.HeroID
						heroID = &id
						break
					}
				}
				headURL := ""
				if p.HeadImg != "" {
					headURL = "/assets/" + resolveAssetPath(p.HeadImg)
				} else {
					headURL = "/seed/heroes/default-head-silhouette.png" // fallback
				}
				rows = append(rows, ResolvedRow{
					Row:       row,
					PlayerIdx: pi,
					Name:      p.Name,
					HeadURL:   headURL,
					HeroID:    heroID,
					Role:      p.Role,
				})
			} else {
				// Empty slot: show silhouette
				rows = append(rows, ResolvedRow{
					Row:       row,
					PlayerIdx: -1,
					Name:      "",
					HeadURL:   "/seed/heroes/default-head-silhouette.png",
				})
			}
		}
		out[side] = rows
	}
	return out
}

// resolveAssetPath turns an asset reference like "/seed/heroes/1.png" into a
// browsable /assets/... URL, or keeps it as-is if it already is one.
func resolveAssetPath(asset string) string {
	if strings.HasPrefix(asset, "/assets/") {
		return asset[8:] // strip leading /assets/
	}
	if strings.HasPrefix(asset, "/seed/") {
		return asset // keep seed path as-is for now
	}
	return asset
}

// broadcastHeadsLocked now includes lineupRev and resolved rows.
func (s *Service) broadcastHeadsLocked(instant bool) {
	h := s.frame.Heads
	now := time.Now()
	if h.HideAt > 0 && now.UnixMilli() >= h.HideAt {
		h.Visible = HeadsVisible{}
		h.HideAt = 0
		s.frame.Heads = h
	}
	rv := s.resolveHeadRows(now)
	payload := map[string]any{
		"seq":       h.Seq,
		"visible":   h.Visible,
		"lineupRev": h.LineupRev,
		"resolved":  rv,
		"hideAt":    h.HideAt,
		"instant":   instant,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	s.hub.Broadcast(sse.Event{Name: "frame-heads", Data: b})
}

// FrameHeads returns the current public heads state.
func (s *Service) FrameHeads() map[string]any {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	return s.headsPayloadLocked(time.Now())
}

// FrameSetHeads updates one or both sides (partial update), bumps the heads
// sequence, persists and broadcasts the small frame-heads SSE event.
func (s *Service) FrameSetHeads(blue, red *bool) map[string]any {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	now := time.Now()
	cur := s.frame.Heads
	if cur.HideAt > 0 && now.UnixMilli() >= cur.HideAt {
		cur.Visible = HeadsVisible{}
		cur.HideAt = 0
	}
	old := cur.Visible
	if blue != nil {
		cur.Visible.Blue = *blue
	}
	if red != nil {
		cur.Visible.Red = *red
	}
	s.applyHeadsLocked(cur, old, now)
	return s.headsPayloadLocked(now)
}

// FrameToggleHeads flips one side, or both: "both" hides both when either is
// visible and shows both otherwise.
func (s *Service) FrameToggleHeads(side string) (map[string]any, error) {
	if side != "blue" && side != "red" && side != "both" {
		return nil, &draft.LineupError{Code: "INVALID_SIDE", Message: "side must be blue, red or both"}
	}
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	now := time.Now()
	cur := s.frame.Heads
	if cur.HideAt > 0 && now.UnixMilli() >= cur.HideAt {
		cur.Visible = HeadsVisible{}
		cur.HideAt = 0
	}
	old := cur.Visible
	switch side {
	case "blue":
		cur.Visible.Blue = !cur.Visible.Blue
	case "red":
		cur.Visible.Red = !cur.Visible.Red
	case "both":
		show := !(cur.Visible.Blue || cur.Visible.Red)
		cur.Visible = HeadsVisible{Blue: show, Red: show}
	}
	s.applyHeadsLocked(cur, old, now)
	return s.headsPayloadLocked(now), nil
}

func (s *Service) applyHeadsLocked(cur HeadsState, old HeadsVisible, now time.Time) {
	// Auto-hide timer starts whenever a side transitions hidden -> visible.
	newlyVisible := (cur.Visible.Blue && !old.Blue) || (cur.Visible.Red && !old.Red)
	if newlyVisible {
		if sec := s.autoHideHeadsSec(); sec > 0 {
			cur.HideAt = now.Add(time.Duration(sec) * time.Second).UnixMilli()
		} else {
			cur.HideAt = 0
		}
	}
	if !cur.Visible.Blue && !cur.Visible.Red {
		cur.HideAt = 0
	}
	cur.Seq++
	cur.LineupRev++ // bump revision on any heads change
	s.frame.Heads = cur
	_ = s.saveFrameLocked()
	s.broadcastHeadsLocked(false)
}

// autoHideHeadsSec reads the setting without taking s.mu (frameMu callers
// cannot take s.mu because state commits hold s.mu and then take frameMu).
func (s *Service) autoHideHeadsSec() int {
	return int(s.autoHideHeads.Load())
}

// nextHeadsDeadline reports the next frame-heads auto-hide deadline.
func (s *Service) nextHeadsDeadline() (time.Time, bool) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	h := s.frame.Heads
	if h.HideAt > 0 && (h.Visible.Blue || h.Visible.Red) {
		return time.UnixMilli(h.HideAt), true
	}
	return time.Time{}, false
}

// tickHeads hides visible heads once their auto-hide deadline passed.
func (s *Service) tickHeads(now time.Time) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	h := s.frame.Heads
	if h.HideAt <= 0 || now.UnixMilli() < h.HideAt || (!h.Visible.Blue && !h.Visible.Red) {
		return
	}
	old := h.Visible
	h.Visible = HeadsVisible{}
	h.HideAt = 0
	s.applyHeadsLocked(h, old, now)
}

// resetHeadsOnLifecycle sets the default hidden state after server start, new
// game or Reset. When autoShow is true both sides are shown (with optional
// auto-hide).
func (s *Service) resetHeadsOnLifecycle(defaultVisible, autoShow bool, autoHideSec int) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	now := time.Now()
	cur := s.frame.Heads
	vis := HeadsVisible{Blue: defaultVisible, Red: defaultVisible}
	if autoShow {
		vis = HeadsVisible{Blue: true, Red: true}
	}
	cur.Visible = vis
	if autoShow && autoHideSec > 0 {
		cur.HideAt = now.Add(time.Duration(autoHideSec) * time.Second).UnixMilli()
	} else {
		cur.HideAt = 0
	}
	cur.Seq++
	cur.LineupRev++ // bump on lifecycle change too
	s.frame.Heads = cur
	_ = s.saveFrameLocked()
	s.broadcastHeadsLocked(false)
}

// ResetHeadsForReset applies the configured default visibility after an
// explicit Reset Draft, even when the draft was already idle.
func (s *Service) ResetHeadsForReset() {
	st := s.Read()
	s.resetHeadsOnLifecycle(st.Settings.HeadsDefaultVisible, false, st.Settings.AutoHideHeadsSec)
}

// LineupView is the resolved lineup shape exposed to overlays and admin.
type LineupView struct {
	Side     string `json:"side"`
	TeamID   string `json:"teamId"`
	GameNo   int    `json:"gameNo"`
	Mode     string `json:"mode"`
	Order    [5]int `json:"order"`
	Stored   [5]int `json:"storedOrder"`
	Heroes   [5]int `json:"heroes,omitempty"`
	RowCount int    `json:"rowCount"`
}

// LineupsView resolves both sides' current lineups.
func LineupsView(st draft.State) map[string]LineupView {
	out := map[string]LineupView{}
	for _, side := range []string{draft.SideBlue, draft.SideRed} {
		l := draft.CurrentLineup(st, side)
		eff := draft.EffectiveOrderFor(st, side, l)
		out[side] = LineupView{
			Side: side, TeamID: l.TeamID, GameNo: l.GameNo, Mode: l.Mode,
			Order: eff, Stored: l.Order, Heroes: l.Heroes, RowCount: 5,
		}
	}
	return out
}

// LineupSet implements PUT /api/lineup/{side}. The service derives and stores
// the team-scoped lineup for the current game.
func (s *Service) LineupSet(side, mode string, order [5]int, hasOrder bool, copyPrevious bool) (map[string]any, error) {
	if side != draft.SideBlue && side != draft.SideRed {
		return nil, &draft.LineupError{Code: "INVALID_SIDE", Message: "side must be blue or red"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.eng.State()
	teamID := draft.TeamIDForSide(st, side)
	gameNo := st.Tournament.GameNumber()
	ls := append([]draft.Lineup(nil), st.Lineups...)
	if copyPrevious {
		var ok bool
		ls, ok = draft.CopyLineupFromPrevious(ls, teamID, gameNo)
		if !ok {
			return nil, &draft.LineupError{Code: "NO_PREVIOUS_LINEUP", Message: "no previous-game lineup to copy"}
		}
	} else {
		if mode == "" {
			mode = draft.LineupCustom
		}
		if err := draft.ValidateLineupRequest(st, side, mode, order, hasOrder); err != nil {
			return nil, err
		}
		l := draft.Lineup{TeamID: teamID, GameNo: gameNo, Mode: mode, Order: order}
		switch mode {
		case draft.LineupDraft:
			l.Order = draft.DraftOrder(st, side)
		case draft.LineupPlayer:
			l.Order = draft.DefaultOrder()
		case draft.LineupLane:
			l.Order = draft.LaneOrder(st, side)
		case draft.LineupCustom:
			l.Order = order
		case draft.LineupHeroes:
			l.Order = order
			if hasOrder && draft.IsValidOrder(order) {
				for i, pi := range order {
					for _, lk := range st.Draft.Picks[side] {
						if lk.PlayerIndex == pi && lk.HeroID != 0 {
							l.Heroes[i] = lk.HeroID
						}
					}
				}
			}
		}
		ls = draft.SetLineup(ls, l)
	}
	s.eng.ReplaceLineups(ls)
	after := s.eng.Snapshot()
	s.commitStateLocked(after)
	return s.lineupResponse(after, side), nil
}

// --- New atomic lineup reorder endpoints ---

// handleLineupSwap implements POST /api/lineup/{side}/swap
func (s *Server) handleLineupSwap(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	req := struct {
		I   int   `json:"i"`
		J   int   `json:"j"`
		Rev int64 `json:"expectedRev"`
	}{}
	if !readJSON(w, r, &req) {
		return
	}
	if req.I < 0 || req.I > 4 || req.J < 0 || req.J > 4 || req.I == req.J {
		writeError(w, http.StatusBadRequest, "INVALID_ORDER", "swap indices must be 0..4 and different")
		return
	}
	out, err := s.svc.LineupSwap(r.Context(), side, req.I, req.J, req.Rev)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// LineupSwap resolves and stores a swap of two row positions for a side.
// Returns the new order and lineupRev, or STALE_LINEUP / INVALID_ORDER.
func (s *Service) LineupSwap(ctx context.Context, side string, i, j int, expectedRev int64) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.eng.State()
	if st.Revision != expectedRev {
		return nil, &draft.LineupError{Code: "STALE_LINEUP", Message: "lineup revision mismatch; reload and retry"}
	}
	if side != draft.SideBlue && side != draft.SideRed {
		return nil, &draft.LineupError{Code: "INVALID_SIDE", Message: "side must be blue or red"}
	}
	if i < 0 || i > 4 || j < 0 || j > 4 || i == j {
		return nil, &draft.LineupError{Code: "INVALID_ORDER", Message: "swap indices must be 0..4 and different"}
	}
	ls := append([]draft.Lineup(nil), st.Lineups...)
	teamID := draft.TeamIDForSide(st, side)
	gameNo := st.Tournament.GameNumber()
	var l draft.Lineup
	var ok bool
	l, ok = draft.FindLineup(ls, teamID, gameNo)
	if !ok {
		l = draft.Lineup{TeamID: teamID, GameNo: gameNo, Mode: draft.LineupCustom, Order: draft.DefaultOrder()}
	}
	// Perform the swap on the order array
	order := append([]int(nil), l.Order[:]...)
	order[i], order[j] = order[j], order[i]
	copy(l.Order[:], order)
	l.Mode = draft.LineupCustom
	ls = draft.SetLineup(ls, l)
	s.eng.ReplaceLineups(ls)
	after := s.eng.Snapshot()
	s.commitStateLocked(after)
	// Bump the global draft revision so SSE carries the change
	return s.lineupResponse(after, side), nil
}

// handleLineupMove implements POST /api/lineup/{side}/move
func (s *Server) handleLineupMove(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	req := struct {
		From int   `json:"from"`
		To   int   `json:"to"`
		Rev  int64 `json:"expectedRev"`
	}{}
	if !readJSON(w, r, &req) {
		return
	}
	if req.From < 0 || req.From > 4 || req.To < 0 || req.To > 4 || req.From == req.To {
		writeError(w, http.StatusBadRequest, "INVALID_ORDER", "move indices must be 0..4 and different")
		return
	}
	out, err := s.svc.LineupMove(r.Context(), side, req.From, req.To, req.Rev)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// LineupMove removes the player at `from` and inserts it at `to`, shifting the
// intervening rows. Returns the new order and lineupRev, or STALE_LINEUP / INVALID_ORDER.
func (s *Service) LineupMove(ctx context.Context, side string, from, to int, expectedRev int64) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.eng.State()
	if st.Revision != expectedRev {
		return nil, &draft.LineupError{Code: "STALE_LINEUP", Message: "lineup revision mismatch; reload and retry"}
	}
	if side != draft.SideBlue && side != draft.SideRed {
		return nil, &draft.LineupError{Code: "INVALID_SIDE", Message: "side must be blue or red"}
	}
	if from < 0 || from > 4 || to < 0 || to > 4 || from == to {
		return nil, &draft.LineupError{Code: "INVALID_ORDER", Message: "move indices must be 0..4 and different"}
	}
	ls := append([]draft.Lineup(nil), st.Lineups...)
	teamID := draft.TeamIDForSide(st, side)
	gameNo := st.Tournament.GameNumber()
	var l draft.Lineup
	var ok bool
	l, ok = draft.FindLineup(ls, teamID, gameNo)
	if !ok {
		l = draft.Lineup{TeamID: teamID, GameNo: gameNo, Mode: draft.LineupCustom, Order: draft.DefaultOrder()}
	}
	order := append([]int(nil), l.Order[:]...)
	player := order[from]
	// Remove at `from`
	order = append(order[:from], order[from+1:]...)
	// Insert at `to` (clamp to 0..5)
	insertAt := to
	if insertAt < 0 {
		insertAt = 0
	}
	if insertAt > len(order) {
		insertAt = len(order)
	}
	order = append(order[:insertAt], append([]int{player}, order[insertAt:]...)...)
	copy(l.Order[:], order)
	l.Mode = draft.LineupCustom
	ls = draft.SetLineup(ls, l)
	s.eng.ReplaceLineups(ls)
	after := s.eng.Snapshot()
	s.commitStateLocked(after)
	return s.lineupResponse(after, side), nil
}

// handleLineupReset implements POST /api/lineup/{side}/reset
func (s *Server) handleLineupReset(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	out, err := s.svc.LineupReset(r.Context(), side)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// LineupReset sets the lineup to the default [0,1,2,3,4] (Custom order) for the
// current team/game. Returns the new order and lineupRev.
func (s *Service) LineupReset(ctx context.Context, side string) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.eng.State()
	if st.Revision <= 0 {
		// No revision check for reset on fresh start; just apply.
	}
	if side != draft.SideBlue && side != draft.SideRed {
		return nil, &draft.LineupError{Code: "INVALID_SIDE", Message: "side must be blue or red"}
	}
	ls := append([]draft.Lineup(nil), st.Lineups...)
	teamID := draft.TeamIDForSide(st, side)
	gameNo := st.Tournament.GameNumber()
	var l draft.Lineup
	var ok bool
	l, ok = draft.FindLineup(ls, teamID, gameNo)
	if !ok {
		l = draft.Lineup{TeamID: teamID, GameNo: gameNo, Mode: draft.LineupCustom, Order: draft.DefaultOrder()}
	} else {
		l.Mode = draft.LineupCustom
	}
	l.Order = draft.DefaultOrder()
	ls = draft.SetLineup(ls, l)
	s.eng.ReplaceLineups(ls)
	after := s.eng.Snapshot()
	s.commitStateLocked(after)
	return s.lineupResponse(after, side), nil
}

// handleLineupReverse implements POST /api/lineup/{side}/reverse
func (s *Server) handleLineupReverse(w http.ResponseWriter, r *http.Request) {
	side := r.PathValue("side")
	out, err := s.svc.LineupReverse(r.Context(), side)
	if err != nil {
		writeServiceError(w, err, s.log)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// LineupReverse reverses the current custom order (e.g. [0,1,2,3,4] → [4,3,2,1,0]).
// Returns the new order and lineupRev, or STALE_LINEUP / INVALID_ORDER.
func (s *Service) LineupReverse(ctx context.Context, side string) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.eng.State()
	if st.Revision <= 0 {
		return nil, &draft.LineupError{Code: "STALE_LINEUP", Message: "lineup revision mismatch; reload and retry"}
	}
	if side != draft.SideBlue && side != draft.SideRed {
		return nil, &draft.LineupError{Code: "INVALID_SIDE", Message: "side must be blue or red"}
	}
	ls := append([]draft.Lineup(nil), st.Lineups...)
	teamID := draft.TeamIDForSide(st, side)
	gameNo := st.Tournament.GameNumber()
	var l draft.Lineup
	var ok bool
	l, ok = draft.FindLineup(ls, teamID, gameNo)
	if !ok {
		l = draft.Lineup{TeamID: teamID, GameNo: gameNo, Mode: draft.LineupCustom, Order: draft.DefaultOrder()}
	}
	order := l.Order
	// Reverse in place
	for i, j := 0, len(order)-1; i < j; i, j = i+1, j-1 {
		order[i], order[j] = order[j], order[i]
	}
	l.Order = order
	l.Mode = draft.LineupCustom
	ls = draft.SetLineup(ls, l)
	s.eng.ReplaceLineups(ls)
	after := s.eng.Snapshot()
	s.commitStateLocked(after)
	return s.lineupResponse(after, side), nil
}

// LineupByHeroes stores the order derived from the team's five picked heroes.
func (s *Service) LineupByHeroes(side string, heroIDs []int) (map[string]any, error) {
	if side != draft.SideBlue && side != draft.SideRed {
		return nil, &draft.LineupError{Code: "INVALID_SIDE", Message: "side must be blue or red"}
	}
	if len(heroIDs) != 5 {
		return nil, &draft.LineupError{Code: "INVALID_ORDER", Message: "heroIds must contain exactly 5 hero ids"}
	}
	seen := map[int]bool{}
	for _, h := range heroIDs {
		if h == 0 || seen[h] {
			return nil, &draft.LineupError{Code: "INVALID_ORDER", Message: "heroIds must be 5 distinct hero ids"}
		}
		seen[h] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.eng.State()
	if draft.TeamPickCount(st, side) < 5 {
		return nil, &draft.LineupError{Code: "DRAFT_INCOMPLETE", Message: "all five picks for this team must be locked first"}
	}
	picked := map[int]bool{}
	for _, l := range st.Draft.Picks[side] {
		if l.HeroID != 0 {
			picked[l.HeroID] = true
		}
	}
	for _, h := range heroIDs {
		if !picked[h] {
			return nil, &draft.LineupError{Code: "HERO_NOT_PICKED", Message: fmt.Sprintf("hero %d was not picked by this team", h)}
		}
	}
	order, ok := draft.DeriveByHeroes(st, side, heroIDs)
	if !ok {
		return nil, &draft.LineupError{Code: "HERO_NOT_PICKED", Message: "could not map heroes to picked players"}
	}
	teamID := draft.TeamIDForSide(st, side)
	gameNo := st.Tournament.GameNumber()
	var heroes [5]int
	copy(heroes[:], heroIDs)
	l := draft.Lineup{TeamID: teamID, GameNo: gameNo, Mode: draft.LineupHeroes, Order: order, Heroes: heroes}
	ls := draft.SetLineup(st.Lineups, l)
	s.eng.ReplaceLineups(ls)
	after := s.eng.Snapshot()
	s.commitStateLocked(after)
	return s.lineupResponse(after, side), nil
}

// LineupCopyPrevious copies the team's most recent earlier-game lineup.
func (s *Service) LineupCopyPrevious(side string) (map[string]any, error) {
	return s.LineupSet(side, "", [5]int{}, false, true)
}

func (s *Service) lineupResponse(st draft.State, side string) map[string]any {
	v := LineupsView(st)
	return map[string]any{
		"ok": true, "revision": st.Revision, "lineup": v[side], "lineups": v,
	}
}

// handleHeadsResolved implements GET /api/frame/heads/resolved
func (s *Server) handleHeadsResolved(w http.ResponseWriter, r *http.Request) {
	rv := s.svc.resolveHeadRows(time.Time{})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "resolved": rv, "lineupRev": s.svc.FrameHeads()["lineupRev"]})
}
