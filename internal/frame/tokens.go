package frame

import (
	"regexp"
	"strconv"
	"strings"
)

// TeamTokens are the values available to {blue.*} / {red.*} tokens.
type TeamTokens struct {
	Name  string
	Code  string
	Score int
}

// CasterTokens are the values available to {caster.N.*} tokens (1-based N).
type CasterTokens struct {
	Name string
	Role string
}

// TokenData is the substitution table for text and game-plate templates.
type TokenData struct {
	Blue, Red  TeamTokens
	Game       int
	BestOf     int
	Stage      string
	Tournament string
	Season     string
	Date       string
	Casters    []CasterTokens
}

// tokenRE matches {name}, {blue.code}, {caster.1.role} and similar tokens.
var tokenRE = regexp.MustCompile(`\{([A-Za-z0-9_.]+)\}`)

// ResolveTokens substitutes every known token and replaces unknown tokens
// with the empty string (section 2.3). The result is always plain text: the
// renderer writes it with textContent, so a value containing markup is shown
// literally. Callers building HTML/SVG strings must pass the result through
// EscapeHTML first.
func ResolveTokens(tpl string, d TokenData) string {
	return tokenRE.ReplaceAllStringFunc(tpl, func(m string) string {
		key := m[1 : len(m)-1]
		return tokenValue(key, d)
	})
}

func tokenValue(key string, d TokenData) string {
	team := func(prefix string, t TeamTokens) (string, bool) {
		switch key {
		case prefix + ".name":
			return t.Name, true
		case prefix + ".code":
			return t.Code, true
		case prefix + ".score":
			return strconv.Itoa(t.Score), true
		}
		return "", false
	}
	if v, ok := team("blue", d.Blue); ok {
		return v
	}
	if v, ok := team("red", d.Red); ok {
		return v
	}
	switch key {
	case "game":
		return strconv.Itoa(d.Game)
	case "bo":
		return strconv.Itoa(d.BestOf)
	case "stage":
		return d.Stage
	case "tournament":
		return d.Tournament
	case "season":
		return d.Season
	case "date":
		return d.Date
	}
	if strings.HasPrefix(key, "caster.") {
		rest := strings.TrimPrefix(key, "caster.")
		dot := strings.IndexByte(rest, '.')
		if dot <= 0 {
			return ""
		}
		n, err := strconv.Atoi(rest[:dot])
		if err != nil || n < 1 || n > len(d.Casters) {
			return ""
		}
		c := d.Casters[n-1]
		switch rest[dot+1:] {
		case "name":
			return c.Name
		case "role":
			return c.Role
		}
	}
	return ""
}

// EscapeHTML escapes text for safe interpolation into HTML/SVG markup. It is
// supplied for server-side SVG generation; the browser overlays use
// textContent instead, which never interprets markup.
func EscapeHTML(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&#39;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
