package api

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// MaxCasters is the hard limit from the brief (section 7.1).
const MaxCasters = 6

// CasterRoles are the free-text role suggestions shown in the admin dropdown.
// Any role string is accepted; this list only drives autocomplete.
var CasterRoles = []string{
	"Play-by-Play", "Color Caster", "Analyst", "Host", "Observer", "Producer", "Translator", "Guest",
}

// Caster is one on-air talent. There is deliberately no notes field: only
// these public-safe fields ever reach /api/frame.
type Caster struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Role    string `json:"role"`
	Handle  string `json:"handle,omitempty"`
	Photo   string `json:"photo,omitempty"` // Media Library item id
	Color   string `json:"color"`
	Visible bool   `json:"visible"`
	Order   int    `json:"order"`
}

// CasterShow is the live casters strip state persisted in frame.json.
// Visible toggles the strip; HideAt == 0 means "stay" and otherwise the strip
// auto-hides once the clock passes HideAt (unix ms). AutoShowSec > 0 makes the
// strip appear automatically for that many seconds whenever the game number
// changes.
type CasterShow struct {
	Visible           bool   `json:"visible"`
	HideAt            int64  `json:"hideAt,omitempty"`
	AutoShowSec       int    `json:"autoShowSec"`
	CornerTagCasterID string `json:"cornerTagCasterId,omitempty"`
	CornerTagVisible  bool   `json:"cornerTagVisible"`
	CornerTagName     string `json:"cornerTagName,omitempty"`
}

// CasterPatch is the PATCH body for a caster; nil fields are left untouched.
type CasterPatch struct {
	Name    *string `json:"name"`
	Role    *string `json:"role"`
	Handle  *string `json:"handle"`
	Photo   *string `json:"photo"`
	Color   *string `json:"color"`
	Visible *bool   `json:"visible"`
	Order   *int    `json:"order"`
}

// CasterView is the public/admin list payload.
type CasterView struct {
	Casters []Caster   `json:"casters"`
	Show    CasterShow `json:"show"`
	Roles   []string   `json:"roles"`
	Max     int        `json:"max"`
	Shown   []Caster   `json:"shown"`
	Now     int64      `json:"now"`
}

func validHexColor(c string) bool {
	if len(c) != 7 && len(c) != 4 {
		return false
	}
	if c[0] != '#' {
		return false
	}
	for _, r := range c[1:] {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

func cleanCasterText(s string, max int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > max {
		s = string(r[:max])
	}
	return s
}

// validateCasterPhoto checks that photo is empty or an image/SVG item in the
// Media Library. Caller holds mediaMu or is otherwise safe to call MediaFind.
func (s *Service) validateCasterPhoto(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	it, ok := s.MediaFind(id)
	if !ok {
		return fmt.Errorf("%w: photo %s", ErrMediaNotFound, id)
	}
	if it.Kind != "image" && it.Kind != "svg" {
		return fmt.Errorf("%w: photo must be an image", ErrBadRequest)
	}
	return nil
}

// CastersView returns casters, show state, roles and what the overlay shows.
func (s *Service) CastersView() CasterView {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	now := time.Now()
	list := s.sortedCastersLocked()
	if list == nil {
		list = []Caster{}
	}
	sh := s.frame.CasterShow
	sh.Visible = s.casterShowActiveLocked(now)
	return CasterView{
		Casters: list,
		Show:    sh,
		Roles:   append([]string(nil), CasterRoles...),
		Max:     MaxCasters,
		Shown:   s.shownCastersLocked(now),
		Now:     now.UnixMilli(),
	}
}

// CasterCreate adds a caster. The first caster defaults to visible; the
// caller decides via Visible when provided.
func (s *Service) CasterCreate(c Caster) (Caster, error) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	if len(s.frame.Casters) >= MaxCasters {
		return Caster{}, fmt.Errorf("%w: %d already configured", ErrCasterLimit, len(s.frame.Casters))
	}
	c.Name = cleanCasterText(c.Name, 40)
	if c.Name == "" {
		return Caster{}, fmt.Errorf("%w: caster name is required", ErrBadRequest)
	}
	c.Role = cleanCasterText(c.Role, 40)
	c.Handle = cleanCasterText(c.Handle, 40)
	c.Photo = strings.TrimSpace(c.Photo)
	if err := s.validateCasterPhoto(c.Photo); err != nil {
		return Caster{}, err
	}
	if strings.TrimSpace(c.Color) == "" {
		c.Color = "#C9A84C"
	}
	if !validHexColor(c.Color) {
		return Caster{}, fmt.Errorf("%w: color must be #RGB or #RRGGBB", ErrBadRequest)
	}
	c.ID = "c-" + randomHex(6)
	if c.Order == 0 {
		maxOrder := 0
		for _, other := range s.frame.Casters {
			if other.Order > maxOrder {
				maxOrder = other.Order
			}
		}
		c.Order = maxOrder + 1
	}
	s.frame.Casters = append(s.frame.Casters, c)
	s.frameChangedLocked(true)
	return c, nil
}

// CasterUpdate applies a partial patch to one caster.
func (s *Service) CasterUpdate(id string, p CasterPatch) (Caster, error) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	idx := -1
	for i := range s.frame.Casters {
		if s.frame.Casters[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Caster{}, fmt.Errorf("%w: %s", ErrCasterNotFound, id)
	}
	c := s.frame.Casters[idx]
	if p.Name != nil {
		name := cleanCasterText(*p.Name, 40)
		if name == "" {
			return Caster{}, fmt.Errorf("%w: caster name is required", ErrBadRequest)
		}
		c.Name = name
	}
	if p.Role != nil {
		c.Role = cleanCasterText(*p.Role, 40)
	}
	if p.Handle != nil {
		c.Handle = cleanCasterText(*p.Handle, 40)
	}
	if p.Photo != nil {
		photo := strings.TrimSpace(*p.Photo)
		if err := s.validateCasterPhoto(photo); err != nil {
			return Caster{}, err
		}
		c.Photo = photo
	}
	if p.Color != nil {
		col := strings.TrimSpace(*p.Color)
		if !validHexColor(col) {
			return Caster{}, fmt.Errorf("%w: color must be #RGB or #RRGGBB", ErrBadRequest)
		}
		c.Color = col
	}
	if p.Visible != nil {
		c.Visible = *p.Visible
	}
	if p.Order != nil {
		c.Order = *p.Order
	}
	s.frame.Casters[idx] = c
	if s.frame.CasterShow.CornerTagCasterID == c.ID {
		s.frame.CasterShow.CornerTagName = c.Name
	}
	s.frameChangedLocked(true)
	return c, nil
}

// CasterDelete removes a caster.
func (s *Service) CasterDelete(id string) error {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	idx := -1
	for i := range s.frame.Casters {
		if s.frame.Casters[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("%w: %s", ErrCasterNotFound, id)
	}
	s.frame.Casters = append(s.frame.Casters[:idx], s.frame.Casters[idx+1:]...)
	if s.frame.CasterShow.CornerTagCasterID == id {
		s.frame.CasterShow.CornerTagCasterID = ""
		s.frame.CasterShow.CornerTagName = ""
		s.frame.CasterShow.CornerTagVisible = false
	}
	if len(s.frame.Casters) == 0 {
		s.frame.CasterShow.Visible = false
		s.frame.CasterShow.HideAt = 0
	}
	s.frameChangedLocked(true)
	return nil
}

// CasterSetSettings stores the auto-show duration (0 disables auto-show).
func (s *Service) CasterSetSettings(autoShowSec int) (CasterShow, error) {
	if autoShowSec < 0 || autoShowSec > 600 {
		return CasterShow{}, fmt.Errorf("%w: autoShowSec must be 0..600", ErrBadRequest)
	}
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	s.frame.CasterShow.AutoShowSec = autoShowSec
	s.frameChangedLocked(true)
	return s.frame.CasterShow, nil
}

// CasterSetCornerTag stores the editable mic/name tag shown in the frame's
// red-side corner. It is independent of the caster roster strip visibility.
func (s *Service) CasterSetCornerTag(name string, visible bool) (CasterShow, error) {
	name = cleanCasterText(name, 40)
	if visible && name == "" {
		return CasterShow{}, fmt.Errorf("%w: caster corner name is required when visible", ErrBadRequest)
	}
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	s.frame.CasterShow.CornerTagCasterID = ""
	s.frame.CasterShow.CornerTagName = name
	s.frame.CasterShow.CornerTagVisible = visible
	s.frameChangedLocked(true)
	return s.frame.CasterShow, nil
}

// CasterSelectCornerTag selects one roster entry for the red-corner tag.
func (s *Service) CasterSelectCornerTag(id string, visible bool) (CasterShow, error) {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	for i := range s.frame.Casters {
		if s.frame.Casters[i].ID == id {
			s.frame.CasterShow.CornerTagCasterID = id
			s.frame.CasterShow.CornerTagName = s.frame.Casters[i].Name
			s.frame.CasterShow.CornerTagVisible = visible
			s.frameChangedLocked(true)
			return s.frame.CasterShow, nil
		}
	}
	return CasterShow{}, fmt.Errorf("%w: %s", ErrCasterNotFound, id)
}

// CasterShowStrip shows the casters strip live. stay=true (or seconds <= 0)
// keeps it up until hidden; otherwise it auto-hides after seconds.
func (s *Service) CasterShowStrip(seconds int, stay bool) (CasterShow, error) {
	if seconds < 0 || seconds > 86400 {
		return CasterShow{}, fmt.Errorf("%w: seconds must be 0..86400", ErrBadRequest)
	}
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	sh := &s.frame.CasterShow
	sh.Visible = true
	if stay || seconds == 0 {
		sh.HideAt = 0
	} else {
		sh.HideAt = time.Now().Add(time.Duration(seconds) * time.Second).UnixMilli()
	}
	s.frameChangedLocked(true)
	return *sh, nil
}

// CasterHideStrip hides the casters strip immediately.
func (s *Service) CasterHideStrip() CasterShow {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	s.frame.CasterShow.Visible = false
	s.frame.CasterShow.HideAt = 0
	s.frameChangedLocked(true)
	return s.frame.CasterShow
}

// CasterPhotoRefs lists the media ids used as caster photos (for "where used").
func (s *Service) CasterPhotoRefs(mediaID string) []string {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	names := []string{}
	for _, c := range s.sortedCastersLocked() {
		if c.Photo == mediaID {
			names = append(names, "caster "+c.Name)
		}
	}
	sort.Strings(names)
	return names
}
