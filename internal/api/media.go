package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"mlbb-draft/internal/assets"
	"mlbb-draft/internal/frame"
	"mlbb-draft/internal/media"
)

// MediaFolder groups items in the Media Library. System folders are created
// on first start and cannot be deleted (they may be renamed).
type MediaFolder struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	System bool   `json:"system,omitempty"`
}

// MediaItem is one stored image, sanitized SVG or font.
type MediaItem struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Folder      string   `json:"folder"`
	Kind        string   `json:"kind"` // "image" | "svg" | "font"
	URL         string   `json:"url"`
	MIME        string   `json:"mime"`
	Width       int      `json:"width,omitempty"`
	Height      int      `json:"height,omitempty"`
	StoredBytes int64    `json:"storedBytes"`
	SourceBytes int64    `json:"sourceBytes"`
	Tags        []string `json:"tags"`
	CreatedAt   int64    `json:"createdAt"`
}

// MediaPatch is the PATCH /api/media/{id} body.
type MediaPatch struct {
	Name   *string   `json:"name"`
	Folder *string   `json:"folder"`
	Tags   *[]string `json:"tags"`
}

// MediaUsage says which frame profile references a media item.
type MediaUsage struct {
	ProfileID   string `json:"profileId"`
	ProfileName string `json:"profileName"`
	Where       string `json:"where"`
}

type mediaState struct {
	Folders []MediaFolder `json:"folders"`
	Items   []MediaItem   `json:"items"`
}

var mediaFolderDefaults = []MediaFolder{
	{ID: "season", Name: "Season", System: true},
	{ID: "university", Name: "University", System: true},
	{ID: "teams", Name: "Teams", System: true},
	{ID: "casters", Name: "Casters", System: true},
	{ID: "sponsors", Name: "Sponsors", System: true},
	{ID: "frames", Name: "Frames", System: true},
	{ID: "fonts", Name: "Fonts", System: true},
	{ID: "roles", Name: "Roles", System: true},
	{ID: "misc", Name: "Misc", System: true},
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func (s *Service) loadMediaLibrary() error {
	var ms mediaState
	found, err := s.st.LoadDoc("media.json", &ms)
	if err != nil {
		return fmt.Errorf("load media: %w", err)
	}
	if !found {
		ms = mediaState{Folders: append([]MediaFolder(nil), mediaFolderDefaults...)}
	}
	if ms.Items == nil {
		ms.Items = []MediaItem{}
	}
	have := map[string]bool{}
	for _, f := range ms.Folders {
		have[f.ID] = true
	}
	changed := !found
	for _, f := range mediaFolderDefaults {
		if !have[f.ID] {
			ms.Folders = append(ms.Folders, f)
			changed = true
		}
	}
	for i := range ms.Items {
		if ms.Items[i].Tags == nil {
			ms.Items[i].Tags = []string{}
		}
	}
	s.media = ms
	if changed {
		return s.saveMediaLocked()
	}
	return nil
}

func (s *Service) saveMediaLocked() error {
	if err := s.st.SaveDoc("media.json", &s.media); err != nil {
		s.log.Error("persist media", "err", err)
		return err
	}
	return nil
}

// MediaDir is the on-disk root for content-addressed SVG/font blobs.
func (s *Service) MediaDir() string { return filepath.Join(s.st.Dir(), "media") }

// MediaFolders returns a copy of the folder list.
func (s *Service) MediaFolders() []MediaFolder {
	s.mediaMu.Lock()
	defer s.mediaMu.Unlock()
	return append([]MediaFolder(nil), s.media.Folders...)
}

// MediaList filters the library. folder may be an id, a name, "" or "all".
func (s *Service) MediaList(folder, query, kind string) ([]MediaFolder, []MediaItem) {
	s.mediaMu.Lock()
	defer s.mediaMu.Unlock()
	folders := append([]MediaFolder(nil), s.media.Folders...)
	fid := ""
	if folder != "" && folder != "all" {
		fid = folder
		if f, ok := s.findFolderLocked(folder); ok {
			fid = f.ID
		}
	}
	q := strings.ToLower(strings.TrimSpace(query))
	out := []MediaItem{}
	for _, it := range s.media.Items {
		if fid != "" && it.Folder != fid {
			continue
		}
		if kind != "" && kind != "all" && it.Kind != kind {
			continue
		}
		if q != "" {
			hay := strings.ToLower(it.Name + " " + strings.Join(it.Tags, " "))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, cloneMediaItem(it))
	}
	return folders, out
}

func cloneMediaItem(it MediaItem) MediaItem {
	it.Tags = append([]string{}, it.Tags...)
	return it
}

// MediaFind looks up one item.
func (s *Service) MediaFind(id string) (MediaItem, bool) {
	s.mediaMu.Lock()
	defer s.mediaMu.Unlock()
	it, ok := s.findMediaLocked(id)
	if !ok {
		return MediaItem{}, false
	}
	return cloneMediaItem(it), true
}

func (s *Service) findMediaLocked(id string) (MediaItem, bool) {
	for _, it := range s.media.Items {
		if it.ID == id {
			return it, true
		}
	}
	return MediaItem{}, false
}

// findFolderLocked accepts a folder id or its display name (case-insensitive).
func (s *Service) findFolderLocked(ref string) (MediaFolder, bool) {
	ref = strings.TrimSpace(ref)
	for _, f := range s.media.Folders {
		if f.ID == ref {
			return f, true
		}
	}
	for _, f := range s.media.Folders {
		if strings.EqualFold(f.Name, ref) {
			return f, true
		}
	}
	return MediaFolder{}, false
}

func (s *Service) folderIDLocked(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "misc", nil
	}
	if f, ok := s.findFolderLocked(ref); ok {
		return f.ID, nil
	}
	return "", fmt.Errorf("%w: %s", ErrFolderNotFound, ref)
}

func normalizeTags(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range in {
		for _, part := range strings.Split(raw, ",") {
			t := strings.TrimSpace(part)
			if t == "" {
				continue
			}
			if len([]rune(t)) > 32 {
				t = string([]rune(t)[:32])
			}
			key := strings.ToLower(t)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, t)
			if len(out) >= 20 {
				return out
			}
		}
	}
	return out
}

func cleanMediaName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = strings.TrimSpace(path.Base(name))
	name = strings.Trim(name, ".")
	if name == "" {
		name = "file"
	}
	if r := []rune(name); len(r) > 120 {
		name = string(r[:120])
	}
	return name
}

// mediaKindForFolder picks the optimizer kind for a folder's images.
func mediaKindForFolder(folderID string) assets.Kind {
	switch folderID {
	case "frames":
		return assets.KindFrameArt
	case "casters":
		return assets.KindCasterPhoto
	case "sponsors":
		return assets.KindSponsorLogo
	case "roles":
		return assets.KindIcon
	}
	return assets.KindBrandLogo
}

// AddMediaFile stores one uploaded file in folderRef (id, name or empty for
// Misc), optimizing images, sanitizing SVGs and validating fonts.
func (s *Service) AddMediaFile(folderRef, name string, data []byte, tags []string) (MediaItem, error) {
	s.mediaMu.Lock()
	defer s.mediaMu.Unlock()
	fid, err := s.folderIDLocked(folderRef)
	if err != nil {
		return MediaItem{}, err
	}
	it, err := s.addMediaFileLocked(fid, name, data, tags)
	if err != nil {
		return MediaItem{}, err
	}
	if err := s.saveMediaLocked(); err != nil {
		return MediaItem{}, err
	}
	return cloneMediaItem(it), nil
}

func (s *Service) addMediaFileLocked(folderID, name string, data []byte, tags []string) (MediaItem, error) {
	if len(data) == 0 {
		return MediaItem{}, fmt.Errorf("%w: empty file", ErrUnsupportedMedia)
	}
	clean := cleanMediaName(name)
	ext := strings.ToLower(path.Ext(clean))
	tags = normalizeTags(tags)
	now := time.Now().UnixMilli()
	item := MediaItem{
		ID: "m-" + randomHex(8), Name: clean, Folder: folderID, Tags: tags,
		SourceBytes: int64(len(data)), CreatedAt: now,
	}
	trimmed := strings.TrimSpace(string(data))
	lowerPrefix := strings.ToLower(trimmed)
	if len(lowerPrefix) > 512 {
		lowerPrefix = lowerPrefix[:512]
	}
	isSVG := ext == ".svg" || strings.HasPrefix(lowerPrefix, "<svg") ||
		(strings.HasPrefix(lowerPrefix, "<?xml") && strings.Contains(lowerPrefix, "<svg"))

	switch {
	case isSVG:
		sanitized, err := media.SanitizeSVG(data)
		if err != nil {
			return MediaItem{}, err
		}
		urlPath, err := s.saveMediaBlob(sanitized, ".svg")
		if err != nil {
			return MediaItem{}, err
		}
		item.Kind = "svg"
		item.MIME = "image/svg+xml"
		item.URL = urlPath
		item.StoredBytes = int64(len(sanitized))
	case ext == ".woff2" || ext == ".ttf" || ext == ".otf" || ext == ".woff" || ext == ".eot":
		// Known font extensions go through magic-byte validation; legacy
		// WOFF1/EOT and non-font files are rejected with a specific reason.
		fontExt, mime, err := media.ValidateFont(data)
		if err != nil {
			return MediaItem{}, err
		}
		urlPath, err := s.saveMediaBlob(data, fontExt)
		if err != nil {
			return MediaItem{}, err
		}
		item.Kind = "font"
		item.MIME = mime
		item.URL = urlPath
		item.StoredBytes = int64(len(data))
	case ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp" || ext == ".gif":
		res, err := s.assets.OptimizeBytes(data, mediaKindForFolder(folderID))
		if err != nil {
			return MediaItem{}, err
		}
		urlPath, err := s.assets.StoreResult(res)
		if err != nil {
			return MediaItem{}, err
		}
		item.Kind = "image"
		item.MIME = res.MIME
		item.URL = urlPath
		item.Width = res.Width
		item.Height = res.Height
		item.StoredBytes = int64(len(res.Bytes))
	default:
		// Unknown extension: still accept a font identified by magic bytes.
		if fontExt, mime, err := media.ValidateFont(data); err == nil {
			urlPath, serr := s.saveMediaBlob(data, fontExt)
			if serr != nil {
				return MediaItem{}, serr
			}
			item.Kind = "font"
			item.MIME = mime
			item.URL = urlPath
			item.StoredBytes = int64(len(data))
			break
		}
		return MediaItem{}, fmt.Errorf("%w: %s", ErrUnsupportedMedia, clean)
	}
	s.media.Items = append(s.media.Items, item)
	return item, nil
}

// saveMediaBlob writes a content-addressed SVG/font file under DATA_DIR/media
// and returns its immutable /media/... URL.
func (s *Service) saveMediaBlob(data []byte, ext string) (string, error) {
	sum := sha256.Sum256(data)
	h := hex.EncodeToString(sum[:])
	dir := filepath.Join(s.st.Dir(), "media", h[:2])
	full := filepath.Join(dir, h+ext)
	urlPath := "/media/" + h[:2] + "/" + h + ext
	if _, err := os.Stat(full); err == nil {
		return urlPath, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	if err := os.Rename(name, full); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return urlPath, nil
}

// mediaBlobRE matches content-addressed SVG/font blobs.
var mediaBlobRE = func(p string) bool {
	parts := strings.Split(p, "/")
	if len(parts) != 2 || len(parts[0]) != 2 {
		return false
	}
	name := parts[1]
	dot := strings.LastIndexByte(name, '.')
	if dot != 64 || !strings.HasPrefix(name, parts[0]) {
		return false
	}
	for _, c := range name[:dot] + parts[0] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	switch strings.ToLower(name[dot:]) {
	case ".svg", ".woff2", ".ttf", ".otf":
		return true
	}
	return false
}

// MediaUploadResult is returned by the upload endpoints.
type MediaUploadResult struct {
	Items  []MediaItem `json:"items"`
	Errors []string    `json:"errors,omitempty"`
}

// AddMediaFolder creates a custom folder.
func (s *Service) AddMediaFolder(name string) (MediaFolder, error) {
	s.mediaMu.Lock()
	defer s.mediaMu.Unlock()
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 40 {
		return MediaFolder{}, fmt.Errorf("%w: folder name must be 1..40 characters", ErrBadRequest)
	}
	for _, f := range s.media.Folders {
		if strings.EqualFold(f.Name, name) {
			return MediaFolder{}, fmt.Errorf("%w: %s", ErrFolderExists, name)
		}
	}
	if len(s.media.Folders) >= 200 {
		return MediaFolder{}, fmt.Errorf("%w: too many folders", ErrBadRequest)
	}
	f := MediaFolder{ID: "f-" + randomHex(6), Name: name}
	s.media.Folders = append(s.media.Folders, f)
	if err := s.saveMediaLocked(); err != nil {
		return MediaFolder{}, err
	}
	return f, nil
}

// RenameMediaFolder renames any folder (system folders included).
func (s *Service) RenameMediaFolder(id, name string) (MediaFolder, error) {
	s.mediaMu.Lock()
	defer s.mediaMu.Unlock()
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 40 {
		return MediaFolder{}, fmt.Errorf("%w: folder name must be 1..40 characters", ErrBadRequest)
	}
	idx := -1
	for i, f := range s.media.Folders {
		if f.ID == id {
			idx = i
		} else if strings.EqualFold(f.Name, name) {
			return MediaFolder{}, fmt.Errorf("%w: %s", ErrFolderExists, name)
		}
	}
	if idx < 0 {
		return MediaFolder{}, fmt.Errorf("%w: %s", ErrFolderNotFound, id)
	}
	s.media.Folders[idx].Name = name
	if err := s.saveMediaLocked(); err != nil {
		return MediaFolder{}, err
	}
	return s.media.Folders[idx], nil
}

// DeleteMediaFolder removes an empty custom folder.
func (s *Service) DeleteMediaFolder(id string) error {
	s.mediaMu.Lock()
	defer s.mediaMu.Unlock()
	idx := -1
	for i, f := range s.media.Folders {
		if f.ID == id {
			idx = i
		}
	}
	if idx < 0 {
		return fmt.Errorf("%w: %s", ErrFolderNotFound, id)
	}
	if s.media.Folders[idx].System {
		return fmt.Errorf("%w: %s", ErrFolderSystem, s.media.Folders[idx].Name)
	}
	for _, it := range s.media.Items {
		if it.Folder == id {
			return fmt.Errorf("%w: %s still contains items", ErrFolderNotEmpty, s.media.Folders[idx].Name)
		}
	}
	s.media.Folders = append(s.media.Folders[:idx], s.media.Folders[idx+1:]...)
	return s.saveMediaLocked()
}

// UpdateMedia renames, moves or retags an item.
func (s *Service) UpdateMedia(id string, p MediaPatch) (MediaItem, error) {
	s.mediaMu.Lock()
	defer s.mediaMu.Unlock()
	idx := -1
	for i := range s.media.Items {
		if s.media.Items[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return MediaItem{}, fmt.Errorf("%w: %s", ErrMediaNotFound, id)
	}
	it := s.media.Items[idx]
	if p.Name != nil {
		name := cleanMediaName(*p.Name)
		if strings.TrimSpace(*p.Name) == "" {
			return MediaItem{}, fmt.Errorf("%w: name cannot be empty", ErrBadRequest)
		}
		it.Name = name
	}
	if p.Folder != nil {
		fid, err := s.folderIDLocked(*p.Folder)
		if err != nil {
			return MediaItem{}, err
		}
		if strings.TrimSpace(*p.Folder) == "" {
			return MediaItem{}, fmt.Errorf("%w: folder is required", ErrBadRequest)
		}
		it.Folder = fid
	}
	if p.Tags != nil {
		it.Tags = normalizeTags(*p.Tags)
	}
	s.media.Items[idx] = it
	if err := s.saveMediaLocked(); err != nil {
		return MediaItem{}, err
	}
	return cloneMediaItem(it), nil
}

// MediaUsage lists every profile (live and working copies) that references an
// item, so the admin can block deletion of a used item unless forced.
func (s *Service) MediaUsage(id string) []MediaUsage {
	s.frameMu.Lock()
	defer s.frameMu.Unlock()
	out := []MediaUsage{}
	add := func(p frame.Profile, working bool) {
		for _, ref := range frame.MediaRefs(p) {
			if ref.MediaID != id {
				continue
			}
			where := ref.Where
			if working {
				where = "working copy: " + where
			}
			merged := false
			for i := range out {
				if out[i].ProfileID == p.ID && (strings.Contains(out[i].Where, "working copy") == working) {
					out[i].Where += ", " + ref.Where
					merged = true
					break
				}
			}
			if !merged {
				out = append(out, MediaUsage{ProfileID: p.ID, ProfileName: p.Name, Where: where})
			}
		}
	}
	for _, p := range s.frame.Profiles {
		add(p, false)
	}
	for _, w := range s.frame.Working {
		add(w, true)
	}
	for _, c := range s.frame.Casters {
		if c.Photo != id {
			continue
		}
		out = append(out, MediaUsage{ProfileID: "", ProfileName: "Caster", Where: "caster " + c.Name})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ProfileID != out[j].ProfileID {
			return out[i].ProfileID < out[j].ProfileID
		}
		return out[i].Where < out[j].Where
	})
	return out
}

// DeleteMedia removes an item. Used items are protected (ErrMediaInUse)
// unless force is true. Content-addressed blobs stay on disk because other
// items/profiles may share the same bytes.
func (s *Service) DeleteMedia(id string, force bool) error {
	usage := s.MediaUsage(id)
	s.mediaMu.Lock()
	defer s.mediaMu.Unlock()
	idx := -1
	for i := range s.media.Items {
		if s.media.Items[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("%w: %s", ErrMediaNotFound, id)
	}
	if len(usage) > 0 && !force {
		names := make([]string, 0, len(usage))
		for _, u := range usage {
			names = append(names, u.ProfileName)
		}
		return fmt.Errorf("%w: used by %s", ErrMediaInUse, strings.Join(names, ", "))
	}
	s.media.Items = append(s.media.Items[:idx], s.media.Items[idx+1:]...)
	return s.saveMediaLocked()
}

// ImportMediaZip extracts a ZIP in memory and imports every supported file,
// creating folders from the archive's directory structure. Unsupported file
// types are reported in skipped; unsafe archives fail before anything is
// stored.
func (s *Service) ImportMediaZip(folderRef string, archive []byte, tags []string) (items []MediaItem, skipped []string, err error) {
	files, err := media.ReadZip(archive)
	if err != nil {
		return nil, nil, err
	}
	s.mediaMu.Lock()
	defer s.mediaMu.Unlock()
	baseFolder, err := s.folderIDLocked(folderRef)
	if err != nil {
		return nil, nil, err
	}
	origItems := len(s.media.Items)
	origFolders := len(s.media.Folders)
	rollback := func() {
		s.media.Items = s.media.Items[:origItems]
		s.media.Folders = s.media.Folders[:origFolders]
	}
	items = []MediaItem{}
	skipped = []string{}
	for _, f := range files {
		parts := strings.Split(f.Path, "/")
		junk := strings.HasPrefix(path.Base(f.Path), ".") || strings.HasPrefix(f.Path, "__MACOSX/") || strings.Contains(f.Path, "/__MACOSX/")
		if junk {
			continue
		}
		fid := baseFolder
		if dir := path.Dir(f.Path); dir != "." && dir != "" {
			fid, err = s.ensureZipFolderLocked(dir)
			if err != nil {
				rollback()
				return nil, nil, err
			}
		}
		_ = parts
		it, aerr := s.addMediaFileLocked(fid, path.Base(f.Path), f.Data, tags)
		if aerr != nil {
			if errors.Is(aerr, ErrUnsupportedMedia) {
				skipped = append(skipped, f.Path)
				continue
			}
			rollback()
			return nil, nil, fmt.Errorf("%s: %w", f.Path, aerr)
		}
		items = append(items, cloneMediaItem(it))
	}
	if len(items) == 0 {
		rollback()
		return nil, skipped, fmt.Errorf("%w: archive contains no supported media", ErrUnsupportedMedia)
	}
	if err := s.saveMediaLocked(); err != nil {
		rollback()
		return nil, nil, err
	}
	return items, skipped, nil
}

// ensureZipFolderLocked finds or creates a folder for an archive directory.
func (s *Service) ensureZipFolderLocked(dir string) (string, error) {
	name := strings.TrimSpace(strings.Trim(path.Clean(dir), "./"))
	if name == "" {
		return "misc", nil
	}
	if len([]rune(name)) > 60 {
		name = string([]rune(name)[:60])
	}
	for _, f := range s.media.Folders {
		if strings.EqualFold(f.Name, name) {
			return f.ID, nil
		}
	}
	if len(s.media.Folders) >= 200 {
		return "", fmt.Errorf("%w: too many folders in archive", ErrBadRequest)
	}
	f := MediaFolder{ID: "f-" + randomHex(6), Name: name}
	s.media.Folders = append(s.media.Folders, f)
	return f.ID, nil
}
