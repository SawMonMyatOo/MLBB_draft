package draft

import "fmt"

func turnCount(side, action string, count int) Turn {
	return Turn{Side: side, Action: action, Count: count}
}

// RankedPreset returns the ranked draft in turn form: 5 alternating single
// bans (10 turns), picks Blue 1, Red 2, Blue 2, Red 2, Blue 2, Red 1 (6 turns,
// 10 picks) and the final swap turn. 17 turns / 21 steps.
func RankedPreset() []Turn {
	t := make([]Turn, 0, 17)
	for i := 0; i < 5; i++ {
		t = append(t, turnCount(SideBlue, ActionBan, 1), turnCount(SideRed, ActionBan, 1))
	}
	t = append(t,
		turnCount(SideBlue, ActionPick, 1),
		turnCount(SideRed, ActionPick, 2),
		turnCount(SideBlue, ActionPick, 2),
		turnCount(SideRed, ActionPick, 2),
		turnCount(SideBlue, ActionPick, 2),
		turnCount(SideRed, ActionPick, 1),
	)
	return append(t, turnCount(SideBoth, ActionSwap, 1))
}

// TournamentPreset returns the 21-step tournament draft in turn form:
// 3 bans each (6 turns), 6 picks (Blue 1, Red 2, Blue 2, Red 1), 2 more bans
// each as single turns, then Red 1, Blue 2, Red 1 picks and the swap turn.
// 18 turns / 21 steps.
func TournamentPreset() []Turn {
	t := make([]Turn, 0, 18)
	for i := 0; i < 3; i++ {
		t = append(t, turnCount(SideBlue, ActionBan, 1), turnCount(SideRed, ActionBan, 1))
	}
	t = append(t,
		turnCount(SideBlue, ActionPick, 1),
		turnCount(SideRed, ActionPick, 2),
		turnCount(SideBlue, ActionPick, 2),
		turnCount(SideRed, ActionPick, 1),
	)
	t = append(t,
		turnCount(SideRed, ActionBan, 1),
		turnCount(SideBlue, ActionBan, 1),
		turnCount(SideRed, ActionBan, 1),
		turnCount(SideBlue, ActionBan, 1),
	)
	t = append(t,
		turnCount(SideRed, ActionPick, 1),
		turnCount(SideBlue, ActionPick, 2),
		turnCount(SideRed, ActionPick, 1),
	)
	return append(t, turnCount(SideBoth, ActionSwap, 1))
}

// Legacy20Preset is the 20-step production sequence found in the old
// draft-state.json, expressed as 17 turns (no swap).
func Legacy20Preset() []Turn {
	t := make([]Turn, 0, 17)
	for i := 0; i < 3; i++ {
		t = append(t, turnCount(SideBlue, ActionBan, 1), turnCount(SideRed, ActionBan, 1))
	}
	t = append(t,
		turnCount(SideBlue, ActionPick, 1),
		turnCount(SideRed, ActionPick, 2),
		turnCount(SideBlue, ActionPick, 2),
		turnCount(SideRed, ActionPick, 1),
	)
	t = append(t,
		turnCount(SideRed, ActionBan, 1),
		turnCount(SideBlue, ActionBan, 1),
		turnCount(SideRed, ActionBan, 1),
		turnCount(SideBlue, ActionBan, 1),
	)
	return append(t,
		turnCount(SideRed, ActionPick, 1),
		turnCount(SideBlue, ActionPick, 2),
		turnCount(SideRed, ActionPick, 1),
	)
}

func Preset(name string) ([]Turn, error) {
	switch name {
	case "ranked":
		return RankedPreset(), nil
	case "tournament":
		return TournamentPreset(), nil
	case "legacy20":
		return Legacy20Preset(), nil
	default:
		return nil, fmt.Errorf("%w: unknown preset %q", ErrInvalidSequence, name)
	}
}

// TurnsFromSteps merges consecutive flat steps with the same side and action
// into turns. Used for legacy flat sequences and the legacy steps API.
func TurnsFromSteps(steps []Step) []Turn {
	if len(steps) == 0 {
		return nil
	}
	out := make([]Turn, 0, len(steps))
	for _, s := range steps {
		if n := len(out); n > 0 && out[n-1].Side == s.Side && out[n-1].Action == s.Action {
			out[n-1].Count++
			continue
		}
		out = append(out, Turn{Side: s.Side, Action: s.Action, Count: 1})
	}
	return out
}

// ExpandedSeq is the flat expansion of a turn list plus index lookups.
type ExpandedSeq struct {
	Turns  []Turn
	Steps  []Step
	TurnOf []int // per step: 0-based turn index
	InTurn []int // per step: 0-based slot within its turn
}

// ExpandTurns flattens turns into individual steps.
func ExpandTurns(turns []Turn) ExpandedSeq {
	ex := ExpandedSeq{Turns: turns}
	for ti, t := range turns {
		n := t.Count
		if n < 1 {
			n = 1
		}
		for k := 0; k < n; k++ {
			ex.Steps = append(ex.Steps, Step{Side: t.Side, Action: t.Action})
			ex.TurnOf = append(ex.TurnOf, ti)
			ex.InTurn = append(ex.InTurn, k)
		}
	}
	return ex
}

// TurnAt returns the turn containing the flat step index.
func (ex ExpandedSeq) TurnAt(step int) int {
	if step < 0 || step >= len(ex.TurnOf) {
		return -1
	}
	return ex.TurnOf[step]
}

// SlotTotals returns how many ban/pick slots each side owns for an action.
func SlotTotals(turns []Turn) map[string]map[string]int {
	out := map[string]map[string]int{
		SideBlue: {ActionBan: 0, ActionPick: 0},
		SideRed:  {ActionBan: 0, ActionPick: 0},
	}
	for _, t := range turns {
		if t.Action != ActionBan && t.Action != ActionPick {
			continue
		}
		if _, ok := out[t.Side]; !ok {
			continue
		}
		n := t.Count
		if n < 1 {
			n = 1
		}
		out[t.Side][t.Action] += n
	}
	return out
}

// TurnDurationMs is the total duration for one turn. A per-turn TimerSec
// override wins over the action timer setting; the value is never multiplied
// by the turn's slot count.
func TurnDurationMs(s Settings, t Turn) int64 {
	var sec int
	if t.TimerSec != nil {
		sec = *t.TimerSec
	} else {
		switch t.Action {
		case ActionBan:
			sec = s.BanTimer
		case ActionPick:
			sec = s.PickTimer
		case ActionSwap:
			sec = s.SwapTimer
		}
	}
	if sec < 0 {
		sec = 0
	}
	if sec > 86400 {
		sec = 86400
	}
	return int64(sec) * 1000
}

func ValidateTurn(t Turn, i int) error {
	switch t.Action {
	case ActionBan, ActionPick:
		if t.Side != SideBlue && t.Side != SideRed {
			return fmt.Errorf("%w: turn %d side %q", ErrInvalidSequence, i, t.Side)
		}
		if t.Count < 1 || t.Count > 5 {
			return fmt.Errorf("%w: turn %d count %d (must be 1..5)", ErrInvalidSequence, i, t.Count)
		}
	case ActionSwap:
		if t.Side != SideBoth {
			return fmt.Errorf("%w: turn %d swap must be both sides", ErrInvalidSequence, i)
		}
		if t.Count != 1 {
			return fmt.Errorf("%w: turn %d swap count must be 1", ErrInvalidSequence, i)
		}
	default:
		return fmt.Errorf("%w: turn %d action %q", ErrInvalidSequence, i, t.Action)
	}
	if t.TimerSec != nil && (*t.TimerSec < 0 || *t.TimerSec > 86400) {
		return fmt.Errorf("%w: turn %d timerSec %d", ErrInvalidSequence, i, *t.TimerSec)
	}
	return nil
}

// ValidateSequence checks a turn list: non-empty, valid turns, no two adjacent
// turns sharing side+action (they would be one turn), at most one swap and only
// as the final turn, and at most five picks per side.
func ValidateSequence(turns []Turn) error {
	if len(turns) == 0 {
		return fmt.Errorf("%w: empty", ErrInvalidSequence)
	}
	picks := map[string]int{SideBlue: 0, SideRed: 0}
	for i, t := range turns {
		if err := ValidateTurn(t, i); err != nil {
			return err
		}
		if i > 0 && turns[i-1].Side == t.Side && turns[i-1].Action == t.Action {
			return fmt.Errorf("%w: turns %d and %d are the same side and action; combine them", ErrInvalidSequence, i-1, i)
		}
		if t.Action == ActionSwap && i != len(turns)-1 {
			return fmt.Errorf("%w: turn %d swap must be the last turn", ErrInvalidSequence, i)
		}
		if t.Action == ActionPick {
			picks[t.Side] += t.Count
		}
	}
	for _, side := range []string{SideBlue, SideRed} {
		if picks[side] > 5 {
			return fmt.Errorf("%w: %s has %d picks (max 5)", ErrInvalidSequence, side, picks[side])
		}
	}
	return nil
}
