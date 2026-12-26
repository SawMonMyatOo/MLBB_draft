package store

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"mlbb-draft/internal/draft"
)

var (
	ErrBadBackup = errors.New("invalid backup archive")
	assetPathRE  = regexp.MustCompile(`^assets/[0-9a-f]{2}/[0-9a-f]{64}\.(png|jpg|jpeg|webp|gif)$`)
	mediaPathRE  = regexp.MustCompile(`^media/[0-9a-f]{2}/[0-9a-f]{64}\.(svg|woff2|ttf|otf)$`)
	backupDocs   = map[string]bool{"state.json": true, "heroes.json": true, "spells.json": true, "frame.json": true, "media.json": true}
)

const (
	maxBackupBytes  = 512 << 20
	maxAssetBytes   = 24 << 20
	maxCatalogBytes = 4 << 20
)

// Backup streams a zip of state.json, the catalogs and all content-addressed
// assets. It does not include temporary or unrelated files.
func (s *Store) Backup(w io.Writer) error {
	zw := zip.NewWriter(w)
	walkErr := filepath.WalkDir(s.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != s.dir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(s.dir, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		include := backupDocs[name] || assetPathRE.MatchString(name) || mediaPathRE.MatchString(name)
		if !include {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		hdr, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		hdr.Name = name
		if strings.HasPrefix(name, "assets/") || strings.HasPrefix(name, "media/") {
			hdr.Method = zip.Store
		} else {
			hdr.Method = zip.Deflate
		}
		fw, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(fw, io.LimitReader(f, maxAssetBytes+1))
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	if walkErr != nil {
		_ = zw.Close()
		return walkErr
	}
	return zw.Close()
}

// Restore validates and extracts a backup zip over the data directory. Only
// exact catalog names and content-addressed asset paths are accepted.
func (s *Store) Restore(r io.ReaderAt, size int64) error {
	if size <= 0 || size > maxBackupBytes {
		return fmt.Errorf("%w: size %d", ErrBadBackup, size)
	}
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBadBackup, err)
	}
	if err := s.Flush(); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(s.dir, ".restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	var total int64
	gotState := false
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := f.Name
		isJSON := backupDocs[name]
		isAsset := assetPathRE.MatchString(name) || mediaPathRE.MatchString(name)
		if !isJSON && !isAsset {
			return fmt.Errorf("%w: unexpected entry %q", ErrBadBackup, name)
		}
		limit := int64(maxCatalogBytes)
		if isAsset {
			limit = maxAssetBytes
		}
		if f.UncompressedSize64 > uint64(limit) {
			return fmt.Errorf("%w: entry too large %q", ErrBadBackup, name)
		}
		total += int64(f.UncompressedSize64)
		if total > maxBackupBytes {
			return fmt.Errorf("%w: archive too large", ErrBadBackup)
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("%w: %v", ErrBadBackup, err)
		}
		data, err := io.ReadAll(io.LimitReader(rc, limit+1))
		_ = rc.Close()
		if err != nil {
			return fmt.Errorf("%w: %v", ErrBadBackup, err)
		}
		if int64(len(data)) > limit {
			return fmt.Errorf("%w: entry too large %q", ErrBadBackup, name)
		}
		dst := filepath.Join(tmp, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return err
		}
		if name == "state.json" {
			gotState = true
		}
	}
	if !gotState {
		return fmt.Errorf("%w: missing state.json", ErrBadBackup)
	}

	// Validate before replacing anything live.
	var st draft.State
	if err := readJSONFile(filepath.Join(tmp, "state.json"), &st); err != nil {
		return fmt.Errorf("%w: state.json: %v", ErrBadBackup, err)
	}
	for _, name := range []string{"heroes.json", "spells.json", "frame.json", "media.json"} {
		p := filepath.Join(tmp, name)
		if _, err := os.Stat(p); err != nil {
			continue
		}
		switch name {
		case "heroes.json":
			var h []draft.Hero
			if err := readJSONFile(p, &h); err != nil {
				return fmt.Errorf("%w: %s: %v", ErrBadBackup, name, err)
			}
		case "spells.json":
			var sp []draft.Spell
			if err := readJSONFile(p, &sp); err != nil {
				return fmt.Errorf("%w: %s: %v", ErrBadBackup, name, err)
			}
		default:
			var v any
			if err := readJSONFile(p, &v); err != nil {
				return fmt.Errorf("%w: %s: %v", ErrBadBackup, name, err)
			}
		}
	}

	for _, name := range []string{"state.json", "heroes.json", "spells.json", "frame.json", "media.json"} {
		b, err := os.ReadFile(filepath.Join(tmp, name))
		if os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		if err := writeFileAtomic(filepath.Join(s.dir, name), b, 0o644); err != nil {
			return err
		}
	}
	for _, dir := range []string{"assets", "media"} {
		srcAssets := filepath.Join(tmp, dir)
		if err := filepath.WalkDir(srcAssets, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(tmp, path)
			if err != nil {
				return err
			}
			dst := filepath.Join(s.dir, rel)
			if _, err := os.Stat(dst); err == nil {
				return nil
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			return os.Rename(path, dst)
		}); err != nil {
			return err
		}
	}
	return nil
}

func readJSONFile(path string, dst any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}
