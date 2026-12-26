package seed

import (
	"embed"
	"encoding/json"

	"mlbb-draft/internal/draft"
)

//go:embed heroes.json spells.json players.json
var files embed.FS

var (
	heroes  []draft.Hero
	spells  []draft.Spell
	players map[string]string
)

func init() {
	if err := json.Unmarshal(mustRead("heroes.json"), &heroes); err != nil {
		panic("seed heroes.json: " + err.Error())
	}
	if err := json.Unmarshal(mustRead("spells.json"), &spells); err != nil {
		panic("seed spells.json: " + err.Error())
	}
	if err := json.Unmarshal(mustRead("players.json"), &players); err != nil {
		panic("seed players.json: " + err.Error())
	}
}

func mustRead(name string) []byte {
	b, err := files.ReadFile(name)
	if err != nil {
		panic("seed embed " + name + ": " + err.Error())
	}
	return b
}

func Heroes() []draft.Hero {
	out := make([]draft.Hero, len(heroes))
	copy(out, heroes)
	return out
}

func Spells() []draft.Spell {
	out := make([]draft.Spell, len(spells))
	copy(out, spells)
	return out
}

// PlayerPhoto returns the bundled cutout for a player slot. Bundled files are
// already optimised (web/site/seed/players/<side><n>.png), so the import step
// only stores them; the reference is the stable seed path.
func PlayerPhoto(side string, i int) string {
	key := side + itoa(i+1)
	if ref, ok := players[key]; ok {
		return ref
	}
	return ""
}

func itoa(n int) string {
	if n <= 0 {
		return "0"
	}
	var b [4]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// DefaultTeam builds a fresh team. Player photos come from the bundled
// cutouts (seed/players) and are imported into the asset store on first start.
func DefaultTeam(side, name, code string) draft.Team {
	roles := [5]string{"EXP", "Jungle", "Mid", "Gold", "Roam"}
	t := draft.Team{Name: name, Code: code}
	for i := range t.Players {
		t.Players[i] = draft.Player{
			Name: "Player " + string(rune('1'+i)),
			Role: roles[i],
			Img:  PlayerPhoto(side, i),
		}
	}
	return t
}

func DefaultState() draft.State {
	return draft.State{
		Revision: 1,
		Sequence: draft.RankedPreset(),
		Blue:     DefaultTeam(draft.SideBlue, "BLUE TEAM", "BLU"),
		Red:      DefaultTeam(draft.SideRed, "RED TEAM", "RED"),
		Draft: draft.Draft{
			Status:  draft.StatusIdle,
			Step:    -1,
			Bans:    map[string][]draft.Lock{draft.SideBlue: {}, draft.SideRed: {}},
			Picks:   map[string][]draft.Lock{draft.SideBlue: {}, draft.SideRed: {}},
			History: []draft.HistoryEntry{},
			Timer:   draft.TimerState{Phase: "idle"},
			OT:      map[string]int64{},
		},
		Settings: draft.DefaultSettings(),
		Tournament: draft.Tournament{
			Name: "MLBB CHAMPIONSHIP SERIES", Stage: "Grand Finals", Match: "Game 1", BestOf: 5,
			Season: "Season 1", GameNo: 1,
		},
	}
}
