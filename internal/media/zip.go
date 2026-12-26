package media

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

// ZIP limits from section 8.1.
const (
	MaxZipArchive      = 50 << 20
	MaxZipFiles        = 500
	MaxZipUncompressed = 200 << 20
	MaxZipEntryBytes   = 50 << 20
)

var (
	// ErrZipUnsafe covers traversal, absolute paths, symlinks, encrypted
	// entries and malformed archives (HTTP 400 ZIP_UNSAFE).
	ErrZipUnsafe = errors.New("unsafe zip archive")
	// ErrZipTooLarge covers archives over 50 MB, more than 500 files or more
	// than 200 MB uncompressed (HTTP 413 ZIP_TOO_LARGE).
	ErrZipTooLarge = errors.New("zip archive too large")
)

// ZipFile is one validated, extracted file. Path is a clean slash path
// relative to the archive root.
type ZipFile struct {
	Path string
	Data []byte
}

// ReadZip validates and reads a ZIP archive entirely in memory. It rejects
// path traversal ("../", absolute paths, drive letters, backslashes),
// symlinks, encrypted entries, too many files, oversized archives and zip
// bombs (declared or actual uncompressed size) before anything is written.
func ReadZip(data []byte) ([]ZipFile, error) {
	if len(data) > MaxZipArchive {
		return nil, fmt.Errorf("%w: archive is %d bytes (max %d)", ErrZipTooLarge, len(data), MaxZipArchive)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrZipUnsafe, err)
	}
	entries := 0
	var declared uint64
	for _, f := range zr.File {
		entries++
		if entries > MaxZipFiles {
			return nil, fmt.Errorf("%w: more than %d files", ErrZipTooLarge, MaxZipFiles)
		}
		if f.Flags&0x1 != 0 {
			return nil, fmt.Errorf("%w: encrypted entry %q", ErrZipUnsafe, f.Name)
		}
		if _, err := cleanZipPath(f.Name); err != nil {
			return nil, err
		}
		declared += f.UncompressedSize64
		if f.UncompressedSize64 > MaxZipEntryBytes {
			return nil, fmt.Errorf("%w: entry %q is too large", ErrZipTooLarge, f.Name)
		}
		if declared > MaxZipUncompressed {
			return nil, fmt.Errorf("%w: more than %d bytes uncompressed", ErrZipTooLarge, MaxZipUncompressed)
		}
	}

	out := make([]ZipFile, 0, len(zr.File))
	var total int64
	for _, f := range zr.File {
		mode := f.Mode()
		if mode&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: symlink %q", ErrZipUnsafe, f.Name)
		}
		name, err := cleanZipPath(f.Name)
		if err != nil {
			return nil, err
		}
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			continue
		}
		if mode&os.ModeType != 0 {
			return nil, fmt.Errorf("%w: special file %q", ErrZipUnsafe, f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrZipUnsafe, err)
		}
		// Read one byte past the limit to catch archives whose headers lie
		// about their uncompressed size.
		b, rerr := io.ReadAll(io.LimitReader(rc, MaxZipEntryBytes+1))
		_ = rc.Close()
		if rerr != nil {
			return nil, fmt.Errorf("%w: %v", ErrZipUnsafe, rerr)
		}
		if len(b) > MaxZipEntryBytes {
			return nil, fmt.Errorf("%w: entry %q expands beyond the entry limit", ErrZipTooLarge, name)
		}
		if uint64(len(b)) != f.UncompressedSize64 {
			return nil, fmt.Errorf("%w: entry %q size mismatch", ErrZipUnsafe, name)
		}
		total += int64(len(b))
		if total > MaxZipUncompressed {
			return nil, fmt.Errorf("%w: more than %d bytes uncompressed", ErrZipTooLarge, MaxZipUncompressed)
		}
		out = append(out, ZipFile{Path: name, Data: b})
	}
	return out, nil
}

// cleanZipPath normalises an archive entry name and rejects anything that
// could escape the destination.
func cleanZipPath(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty path", ErrZipUnsafe)
	}
	if strings.ContainsRune(raw, 0) || strings.Contains(raw, "\\") {
		return "", fmt.Errorf("%w: illegal character in %q", ErrZipUnsafe, raw)
	}
	if strings.HasPrefix(raw, "/") || path.IsAbs(raw) {
		return "", fmt.Errorf("%w: absolute path %q", ErrZipUnsafe, raw)
	}
	// Drive letters ("C:...") and any colon are rejected outright.
	if strings.Contains(raw, ":") {
		return "", fmt.Errorf("%w: drive or colon in %q", ErrZipUnsafe, raw)
	}
	trimmed := strings.TrimSuffix(raw, "/")
	if trimmed == "" {
		return "", fmt.Errorf("%w: invalid path %q", ErrZipUnsafe, raw)
	}
	parts := strings.Split(trimmed, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return "", fmt.Errorf("%w: path traversal in %q", ErrZipUnsafe, raw)
		}
	}
	if path.Clean(trimmed) != trimmed {
		return "", fmt.Errorf("%w: non-canonical path %q", ErrZipUnsafe, raw)
	}
	return trimmed, nil
}
