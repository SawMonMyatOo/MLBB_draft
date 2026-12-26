package media

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
)

// MaxFontBytes caps one uploaded font file (section 6).
const MaxFontBytes = 2 << 20

var (
	// ErrFontInvalid is returned when magic bytes do not match WOFF2/TTF/OTF.
	ErrFontInvalid = errors.New("invalid font file")
	// ErrFontTooLarge is returned when a font exceeds 2 MB.
	ErrFontTooLarge = errors.New("font file too large")
)

// ValidateFont checks the magic bytes of an uploaded font and returns its
// extension and MIME type. Accepted containers: WOFF2 ("wOF2"), TrueType
// (0x00010000 or "true") and OpenType CFF ("OTTO"). Legacy WOFF1, font
// collections and arbitrary files are rejected.
func ValidateFont(data []byte) (ext, mime string, err error) {
	if len(data) > MaxFontBytes {
		return "", "", fmt.Errorf("%w: %d bytes (max %d)", ErrFontTooLarge, len(data), MaxFontBytes)
	}
	if len(data) < 12 {
		return "", "", fmt.Errorf("%w: file is too short", ErrFontInvalid)
	}
	switch {
	case bytes.HasPrefix(data, []byte("wOF2")):
		// WOFF2 header is 48 bytes; a shorter file is truncated.
		if len(data) < 48 {
			return "", "", fmt.Errorf("%w: truncated WOFF2 header", ErrFontInvalid)
		}
		return ".woff2", "font/woff2", nil
	case bytes.HasPrefix(data, []byte("OTTO")):
		return ".otf", "font/otf", nil
	case bytes.HasPrefix(data, []byte{0x00, 0x01, 0x00, 0x00}) || bytes.HasPrefix(data, []byte("true")):
		return ".ttf", "font/ttf", nil
	case bytes.HasPrefix(data, []byte("wOFF")):
		return "", "", fmt.Errorf("%w: WOFF1 is not supported; convert to WOFF2 or TTF", ErrFontInvalid)
	case bytes.HasPrefix(data, []byte("ttcf")):
		return "", "", fmt.Errorf("%w: font collections are not supported", ErrFontInvalid)
	}
	return "", "", fmt.Errorf("%w: unrecognised font signature", ErrFontInvalid)
}

// FontMIME returns the MIME type for a stored font extension.
func FontMIME(ext string) string {
	switch strings.ToLower(ext) {
	case ".woff2":
		return "font/woff2"
	case ".ttf":
		return "font/ttf"
	case ".otf":
		return "font/otf"
	}
	return "application/octet-stream"
}
