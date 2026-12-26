// Package media holds the Media Library safety rules: strict SVG
// sanitization, safe ZIP extraction and font magic-byte validation. None of
// it touches the filesystem.
package media

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// ErrSVGRejected is returned for any SVG that is unsafe or malformed.
var ErrSVGRejected = errors.New("svg rejected")

// MaxSVGBytes caps a source SVG before sanitization.
const MaxSVGBytes = 2 << 20

// svgElements is the complete allow-list of elements we keep. Anything else
// (script, foreignObject, use, image, a, style, animation elements, …) makes
// the whole document rejected.
var svgElements = map[string]bool{
	"svg": true, "g": true, "defs": true, "linearGradient": true, "radialGradient": true,
	"stop": true, "path": true, "rect": true, "circle": true, "ellipse": true, "line": true,
	"polyline": true, "polygon": true, "text": true, "tspan": true, "clipPath": true,
	"mask": true, "title": true, "desc": true,
}

// svgAttrs is the attribute allow-list (matched on the local name).
var svgAttrs = map[string]bool{
	"id": true, "class": true, "version": true, "viewBox": true, "width": true, "height": true,
	"x": true, "y": true, "x1": true, "y1": true, "x2": true, "y2": true,
	"cx": true, "cy": true, "r": true, "rx": true, "ry": true,
	"d": true, "points": true,
	"fill": true, "fill-opacity": true, "fill-rule": true,
	"stroke": true, "stroke-width": true, "stroke-opacity": true, "stroke-linecap": true,
	"stroke-linejoin": true, "stroke-dasharray": true, "stroke-dashoffset": true, "stroke-miterlimit": true,
	"opacity": true, "transform": true,
	"offset": true, "stop-color": true, "stop-opacity": true,
	"gradientUnits": true, "gradientTransform": true, "spreadMethod": true,
	"clip-path": true, "clip-rule": true, "mask": true,
	"font-family": true, "font-size": true, "font-weight": true, "font-style": true,
	"text-anchor": true, "dominant-baseline": true, "letter-spacing": true,
	"preserveAspectRatio": true, "xmlns": true,
}

var (
	svgLocalURLRE = regexp.MustCompile(`^url\(\s*['"]?#[A-Za-z_][A-Za-z0-9_:.-]*['"]?\s*\)$`)
	svgIDRefRE    = regexp.MustCompile(`^#[A-Za-z_][A-Za-z0-9_:.-]*$`)
	svgNS         = map[string]bool{
		"http://www.w3.org/2000/svg":   true,
		"http://www.w3.org/1999/xlink": true,
	}
)

// SanitizeSVG parses an SVG against the allow-list and returns a rebuilt,
// markup-free-of-scripts copy. Unknown elements, event attributes, external
// references, <use>, <foreignObject>, <script>, CSS and DOCTYPE/entities are
// rejected outright (ErrSVGRejected) rather than silently half-cleaned.
func SanitizeSVG(src []byte) ([]byte, error) {
	reject := func(format string, a ...any) ([]byte, error) {
		return nil, fmt.Errorf("%w: %s", ErrSVGRejected, fmt.Sprintf(format, a...))
	}
	if len(src) == 0 {
		return reject("empty file")
	}
	if len(src) > MaxSVGBytes {
		return reject("file exceeds %d bytes", MaxSVGBytes)
	}
	// Case-insensitive guard for constructs that are never acceptable in an
	// SVG asset, before the parser even runs.
	lower := strings.ToLower(string(src))
	for _, bad := range []string{"<!doctype", "<!entity", "<script", "javascript:", "foreignobject"} {
		if strings.Contains(lower, bad) {
			return reject("forbidden construct %q", bad)
		}
	}
	dec := xml.NewDecoder(bytes.NewReader(src))
	dec.Strict = true
	dec.Entity = map[string]string{} // no custom entities

	var out bytes.Buffer
	root := ""
	depth := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return reject("malformed XML: %v", err)
		}
		switch t := tok.(type) {
		case xml.Directive:
			return reject("XML directives are not allowed")
		case xml.ProcInst:
			if !strings.EqualFold(t.Target, "xml") {
				return reject("processing instruction %q is not allowed", t.Target)
			}
		case xml.Comment:
			// dropped
		case xml.CharData:
			if depth > 0 {
				_ = xml.EscapeText(&out, t)
			}
		case xml.StartElement:
			name := t.Name.Local
			if !svgElements[name] {
				return reject("element <%s> is not allowed", name)
			}
			if depth == 0 {
				root = name
				if name != "svg" {
					return reject("root element must be <svg>")
				}
			}
			out.WriteByte('<')
			out.WriteString(name)
			for _, a := range t.Attr {
				if err := validateSVGAttr(a, &out); err != nil {
					return nil, err
				}
			}
			out.WriteByte('>')
			depth++
		case xml.EndElement:
			depth--
			if depth < 0 {
				return reject("unbalanced elements")
			}
			out.WriteString("</")
			out.WriteString(t.Name.Local)
			out.WriteByte('>')
		}
	}
	if root != "svg" || depth != 0 {
		return reject("document is not a complete <svg>")
	}
	return out.Bytes(), nil
}

func validateSVGAttr(a xml.Attr, out *bytes.Buffer) error {
	name := a.Name.Local
	space := a.Name.Space
	// Namespace declarations: only the standard SVG / XLink namespaces.
	if space == "xmlns" || name == "xmlns" {
		val := strings.TrimSpace(a.Value)
		if space == "xmlns" {
			if !svgNS[val] {
				return fmt.Errorf("%w: namespace %q is not allowed", ErrSVGRejected, val)
			}
			// xmlns:xlink="..." — keep only the declaration itself.
			out.WriteString(" xmlns:")
			out.WriteString(name)
			out.WriteString(`="`)
			_ = xml.EscapeText(out, []byte(val))
			out.WriteByte('"')
			return nil
		}
		if val != "" && !svgNS[val] {
			return fmt.Errorf("%w: default namespace %q is not allowed", ErrSVGRejected, val)
		}
		out.WriteString(` xmlns="`)
		_ = xml.EscapeText(out, []byte(val))
		out.WriteByte('"')
		return nil
	}
	// xlink:href / href: internal fragment references only.
	if name == "href" {
		val := strings.TrimSpace(a.Value)
		if !svgIDRefRE.MatchString(val) {
			return fmt.Errorf("%w: href must reference a local #id", ErrSVGRejected)
		}
		out.WriteString(` href="`)
		_ = xml.EscapeText(out, []byte(val))
		out.WriteByte('"')
		return nil
	}
	// Event handlers and unknown attributes (including style) are rejected.
	if strings.HasPrefix(strings.ToLower(name), "on") || !svgAttrs[name] {
		return fmt.Errorf("%w: attribute %q is not allowed", ErrSVGRejected, name)
	}
	val := a.Value
	lv := strings.ToLower(val)
	if strings.Contains(lv, "javascript:") || strings.Contains(lv, "data:") ||
		strings.Contains(lv, "expression(") || strings.Contains(lv, "@import") || strings.Contains(lv, "http://") ||
		strings.Contains(lv, "https://") || strings.Contains(lv, "//") && strings.Contains(lv, "url(") {
		return fmt.Errorf("%w: attribute %q has a forbidden value", ErrSVGRejected, name)
	}
	// url(...) values must point at a local #id (gradients, clips, masks).
	if strings.Contains(lv, "url(") {
		trimmed := strings.TrimSpace(val)
		if !svgLocalURLRE.MatchString(trimmed) {
			return fmt.Errorf("%w: attribute %q may only use local url(#id)", ErrSVGRejected, name)
		}
	}
	out.WriteByte(' ')
	out.WriteString(name)
	out.WriteString(`="`)
	_ = xml.EscapeText(out, []byte(val))
	out.WriteByte('"')
	return nil
}
