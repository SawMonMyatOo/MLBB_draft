package draft

import (
	"fmt"
	"sort"
	"strings"
)

// Lineup modes.
const (
	LineupDraft  = "draft"
	LineupPlayer = "player"
	LineupLane   = "lane"
	LineupCustom = "custom"
	LineupHeroes = "heroes"
)

// ValidLineupMode reports whether mode is one of the stored lineup modes.
func ValidLineupMode(mode string) bool {
	switch mode {
	case LineupDraft, LineupPlayer, LineupLane, LineupCustom, LineupHeroes:
		return true
	}
	return false
}

// IsValidOrder reports whether order is a permutation of 0..4.
func IsValidOrder(order [5]int) bool {
	var seen [5]bool
	for _, v := range order {
		if v < 0 || v > 4 || seen[v] {
			return false
		}
		seen[v] = true
	}
	return true
}

// DefaultOrder is the identity row order 0..4.
func DefaultOrder() [5]int { return [5]int{0, 1, 2, 3, 4} }

// TeamIDForSide returns the stable identity of the team currently on side.
func TeamIDForSide(st State, side string) string {
	if side == SideRed {
		return TeamID(st.Red)
	}
	return TeamID(st.Blue)
}

// FindLineup returns the stored lineup for teamID and gameNo.
func FindLineup(ls []Lineup, teamID string, gameNo int) (Lineup, bool) {
	for _, l := range ls {
		if l.TeamID == teamID && l.GameNo == gameNo {
			return l, true
		}
	}
	return Lineup{}, false
}

// CurrentLineup returns the lineup for the side's current team and game. When
// none is stored it returns the default Custom order lineup.
func CurrentLineup(st State, side string) Lineup {
	teamID := TeamIDForSide(st, side)
	gameNo := st.Tournament.GameNumber()
	if l, ok := FindLineup(st.Lineups, teamID, gameNo); ok {
		if l.Mode == "" {
			l.Mode = LineupCustom
		}
		if !IsValidOrder(l.Order) {
			l.Order = DefaultOrder()
		}
		return l
	}
	return Lineup{TeamID: teamID, GameNo: gameNo, Mode: LineupCustom, Order: DefaultOrder()}
}

// LaneIndex maps a player role/lane label to the canonical lane order
// EXP, Jungle, Mid, Gold, Roam. Unknown labels sort last.
func LaneIndex(role string) int {
	r := strings.ToLower(strings.TrimSpace(role))
	switch {
	case strings.HasPrefix(r, "exp"):
		return 0
	case strings.HasPrefix(r, "jungle"):
		return 1
	case strings.HasPrefix(r, "mid"):
		return 2
	case strings.HasPrefix(r, "gold"):
		return 3
	case strings.HasPrefix(r, "roam"):
		return 4
	}
	return 5
}

func teamPlayers(st State, side string) [5]Player {
	if side == SideRed {
		return st.Red.Players
	}
	return st.Blue.Players
}

// DraftOrder orders players by the slot of their pick lock; players without a
// pick yet follow in original roster order.
func DraftOrder(st State, side string) [5]int {
	locks := st.Draft.Picks[side]
	type pr struct {
		slot, player, pos int
	}
	var picked []pr
	used := [5]bool{}
	for _, l := range locks {
		if l.PlayerIndex < 0 || l.PlayerIndex > 4 || l.Skipped || used[l.PlayerIndex] {
			continue
		}
		used[l.PlayerIndex] = true
		picked = append(picked, pr{l.Slot, l.PlayerIndex, len(picked)})
	}
	sort.SliceStable(picked, func(i, j int) bool {
		if picked[i].slot != picked[j].slot {
			return picked[i].slot < picked[j].slot
		}
		return picked[i].pos < picked[j].pos
	})
	var out [5]int
	n := 0
	for _, p := range picked {
		out[n] = p.player
		n++
	}
	for i := 0; i < 5; i++ {
		if !used[i] {
			out[n] = i
			n++
		}
	}
	return out
}

// LaneOrder orders players by their Role lane (EXP, Jungle, Mid, Gold, Roam),
// preserving roster order for equal/unknown lanes.
func LaneOrder(st State, side string) [5]int {
	players := teamPlayers(st, side)
	idx := [5]int{0, 1, 2, 3, 4}
	sort.SliceStable(idx[:], func(i, j int) bool {
		return LaneIndex(players[idx[i]].Role) < LaneIndex(players[idx[j]].Role)
	})
	return idx
}

// EffectiveOrder resolves the row order (row -> player index) for the side's
// current lineup and game.
func EffectiveOrder(st State, side string) [5]int {
	l := CurrentLineup(st, side)
	return EffectiveOrderFor(st, side, l)
}

// EffectiveOrderFor resolves the row order for an explicit lineup record.
func EffectiveOrderFor(st State, side string, l Lineup) [5]int {
	switch l.Mode {
	case LineupPlayer:
		return DefaultOrder()
	case LineupLane:
		return LaneOrder(st, side)
	case LineupHeroes:
		if IsValidOrder(l.Order) {
			// Re-derive from stored heroes against current picks when possible.
			if derived, ok := DeriveByHeroes(st, side, l.Heroes[:]); ok {
				return derived
			}
			return l.Order
		}
		return DefaultOrder()
	case LineupCustom:
		if IsValidOrder(l.Order) {
			return l.Order
		}
		return DefaultOrder()
	default: // draft
		return DraftOrder(st, side)
	}
}

// DeriveByHeroes maps an ordered list of five hero ids to player indexes using
// the team's current pick locks. It returns false when the draft is incomplete
// or a hero was not picked by that team (callers distinguish via TeamPicks).
func DeriveByHeroes(st State, side string, heroIDs []int) ([5]int, bool) {
	var out [5]int
	if len(heroIDs) != 5 {
		return out, false
	}
	byHero := map[int]int{}
	for _, l := range st.Draft.Picks[side] {
		if l.HeroID != 0 && l.PlayerIndex >= 0 && l.PlayerIndex <= 4 {
			byHero[l.HeroID] = l.PlayerIndex
		}
	}
	seen := map[int]bool{}
	for i, hid := range heroIDs {
		pi, ok := byHero[hid]
		if !ok || seen[pi] {
			return out, false
		}
		seen[pi] = true
		out[i] = pi
	}
	return out, true
}

// TeamPickCount counts real (non-skipped) pick locks for the side.
func TeamPickCount(st State, side string) int {
	n := 0
	for _, l := range st.Draft.Picks[side] {
		if !l.Skipped && l.HeroID != 0 {
			n++
		}
	}
	return n
}

// SetLineup upserts one lineup record in the list.
func SetLineup(ls []Lineup, l Lineup) []Lineup {
	out := append([]Lineup(nil), ls...)
	for i := range out {
		if out[i].TeamID == l.TeamID && out[i].GameNo == l.GameNo {
			out[i] = l
			return out
		}
	}
	return append(out, l)
}

// CopyLineupFromPrevious copies the most recent earlier-game lineup for the
// team into the current game. Returns the new list and whether a source was
// found.
func CopyLineupFromPrevious(ls []Lineup, teamID string, gameNo int) ([]Lineup, bool) {
	var best *Lineup
	for i := range ls {
		l := ls[i]
		if l.TeamID != teamID || l.GameNo == gameNo {
			continue
		}
		if best == nil || l.GameNo > best.GameNo {
			cp := l
			best = &cp
		}
	}
	if best == nil {
		return append([]Lineup(nil), ls...), false
	}
	cp := *best
	cp.GameNo = gameNo
	return SetLineup(ls, cp), true
}

// LineupError lets the API map lineup failures to error codes.
type LineupError struct {
	Code    string
	Message string
}

func (e *LineupError) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// ValidateLineupRequest is shared by the API and tests.
func ValidateLineupRequest(st State, side, mode string, order [5]int, hasOrder bool) error {
	if side != SideBlue && side != SideRed {
		return &LineupError{"INVALID_SIDE", "side must be blue or red"}
	}
	if !ValidLineupMode(mode) {
		return &LineupError{"INVALID_ORDER", fmt.Sprintf("unknown lineup mode %q", mode)}
	}
	if mode == LineupCustom {
		if !hasOrder || !IsValidOrder(order) {
			return &LineupError{"INVALID_ORDER", "custom lineups need a permutation of [0,1,2,3,4]"}
		}
	}
	return nil
}
