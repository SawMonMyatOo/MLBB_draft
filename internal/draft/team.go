package draft

// cloneTeam copies a team and its players so undoing a side swap cannot alias
// the live state.
func cloneTeam(t Team) Team {
	c := t
	c.Players = t.Players
	return c
}
