// Package vdo parses VDO.Ninja viewer links and builds safe iframe URLs.
package vdo

import (
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
)

const (
	defaultHost     = "vdo.ninja"
	allowedHostsEnv = "VDO_ALLOWED_HOSTS"
)

// Code identifies a stable class of parse or build error.
type Code string

const (
	CodeInvalidLink            Code = "INVALID_LINK"
	CodeHostNotAllowed         Code = "HOST_NOT_ALLOWED"
	CodePushLinkNotAllowed     Code = "PUSH_LINK_NOT_ALLOWED"
	CodeDirectorLinkNotAllowed Code = "DIRECTOR_LINK_NOT_ALLOWED"

	// Compatibility aliases; all malformed links share the stable API code.
	CodeInvalidInput  = CodeInvalidLink
	CodeInvalidScheme = CodeInvalidLink
	CodeInvalidURL    = CodeInvalidLink
	CodeForbiddenMode = CodeInvalidLink
	CodeInvalidQuery  = CodeInvalidLink
)

// Error is a stable, machine-readable parser error.
type Error struct {
	Code    Code
	Message string
}

func (e *Error) Error() string { return e.Message }

func fail(code Code, message string) error {
	return &Error{Code: code, Message: message}
}

// Options adds hostnames to the built-in host and VDO_ALLOWED_HOSTS allow-list.
type Options struct {
	AllowedHosts []string
}

// Link is a validated viewer link. Args contains only supported optional
// viewer arguments; StreamID is emitted as the sole view argument.
type Link struct {
	Host     string
	StreamID string
	Args     map[string]string
	Warnings []string
}

var viewerArgs = map[string]struct{}{
	"audience":     {},
	"config":       {},
	"cover":        {},
	"password":     {},
	"room":         {},
	"salt":         {},
	"scene":        {},
	"solo":         {},
	"videobitrate": {},
	"view":         {},
}

var forbiddenArgs = map[string]struct{}{
	"control": {}, "controlroom": {}, "roomid": {},
}

// Parse accepts a bare stream ID, an HTTPS viewer URL, or VDO.Ninja's
// /view?push=ID publisher URL, preserving its "view" room.
func Parse(input string) (Link, error) {
	return ParseWithOptions(input, Options{})
}

// ParseWithOptions behaves like Parse, with additional explicitly allowed hosts.
func ParseWithOptions(input string, opts Options) (Link, error) {
	input = normalizeShorthand(input)
	if input == "" || strings.TrimSpace(input) != input {
		return Link{}, fail(CodeInvalidLink, "expected a stream ID or HTTPS viewer URL")
	}
	if strings.ContainsAny(input, "\\\r\n\t ") {
		return Link{}, fail(CodeInvalidLink, "input contains whitespace or a backslash")
	}

	if !strings.Contains(input, "://") {
		parsed, err := url.Parse(input)
		if err != nil {
			return Link{}, fail(CodeInvalidLink, "invalid stream ID")
		}
		if parsed.Scheme != "" || strings.ContainsAny(input, "/?#:@") {
			if parsed.Scheme != "" && parsed.Scheme != "https" {
				return Link{}, fail(CodeInvalidLink, "only HTTPS viewer URLs are supported")
			}
			return Link{}, fail(CodeInvalidLink, "invalid stream ID")
		}
		if !validStreamID(input) {
			return Link{}, fail(CodeInvalidLink, "invalid stream ID")
		}
		return Link{
			Host:     defaultHost,
			StreamID: input,
			Args:     map[string]string{},
		}, nil
	}

	u, err := url.Parse(input)
	if err != nil {
		return Link{}, fail(CodeInvalidLink, "invalid viewer URL")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return Link{}, fail(CodeInvalidLink, "only HTTPS viewer URLs are supported")
	}
	if u.Opaque != "" || u.User != nil || u.Fragment != "" || strings.Contains(input, "#") {
		return Link{}, fail(CodeInvalidLink, "URL credentials, opaque URLs, and fragments are not allowed")
	}
	if u.RawQuery == "" {
		return Link{}, fail(CodeInvalidLink, "viewer URL must contain a view stream ID")
	}
	if u.Port() != "" && u.Port() != "443" {
		return Link{}, fail(CodeInvalidLink, "non-default URL ports are not allowed")
	}
	host := strings.ToLower(u.Hostname())
	if !validHostname(host) {
		return Link{}, fail(CodeInvalidLink, "invalid viewer host")
	}
	if !strings.EqualFold(u.Host, host) && !strings.EqualFold(u.Host, host+":443") {
		return Link{}, fail(CodeInvalidLink, "invalid viewer authority")
	}
	if !isAllowedHost(host, opts) {
		return Link{}, fail(CodeHostNotAllowed, "viewer host is not allowed")
	}
	if u.RawPath != "" && u.EscapedPath() != "/" {
		return Link{}, fail(CodeInvalidLink, "encoded URL paths are not allowed")
	}
	roomPath := ""
	if u.Path == "/view" || u.Path == "/view/" {
		roomPath = "view"
	} else if u.Path != "" && u.Path != "/" {
		path := strings.ToLower(strings.Trim(u.Path, "/"))
		firstPathPart := strings.SplitN(path, "/", 2)[0]
		if firstPathPart == "push" {
			return Link{}, fail(CodePushLinkNotAllowed, "publishing links are not supported")
		}
		if firstPathPart == "director" {
			return Link{}, fail(CodeDirectorLinkNotAllowed, "director links are not supported")
		}
		return Link{}, fail(CodeInvalidLink, "only root viewer URLs are supported")
	}

	values, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return Link{}, fail(CodeInvalidLink, "malformed viewer query")
	}
	for _, entries := range values {
		for _, value := range entries {
			if hasUnsafeValue(value) {
				return Link{}, fail(CodeInvalidLink, "query values cannot contain line breaks, fragments, or nested URLs")
			}
		}
	}
	for rawKey := range values {
		key := strings.ToLower(rawKey)
		if key == "push" && roomPath == "" {
			return Link{}, fail(CodePushLinkNotAllowed, "publishing links are not supported")
		}
		if key == "director" {
			return Link{}, fail(CodeDirectorLinkNotAllowed, "director links are not supported")
		}
		if roomPath != "" && key != "push" {
			return Link{}, fail(CodeInvalidLink, "room-path publishing URLs may contain only one push stream ID")
		}
		if _, forbidden := forbiddenArgs[key]; forbidden {
			return Link{}, fail(CodeInvalidLink, "unsupported link mode")
		}
	}

	canonical := make(map[string][]string, len(values))
	for rawKey, entries := range values {
		key := strings.ToLower(rawKey)
		canonical[key] = append(canonical[key], entries...)
	}
	if roomPath != "" {
		pushValues := canonical["push"]
		if len(canonical) != 1 || len(pushValues) != 1 || !validStreamID(pushValues[0]) {
			return Link{}, fail(CodeInvalidLink, "room-path publishing URL must contain exactly one valid push stream ID")
		}
		return Link{
			Host:     host,
			StreamID: pushValues[0],
			Args:     map[string]string{"room": roomPath},
		}, nil
	}
	viewValues := canonical["view"]
	if len(viewValues) != 1 || !validStreamID(viewValues[0]) {
		return Link{}, fail(CodeInvalidLink, "viewer URL must contain exactly one valid view argument")
	}

	args := make(map[string]string)
	var dropped []string
	for key, entries := range canonical {
		if key == "view" {
			continue
		}
		if _, ok := viewerArgs[key]; !ok {
			dropped = append(dropped, key)
			continue
		}
		if len(entries) != 1 {
			return Link{}, fail(CodeInvalidLink, fmt.Sprintf("viewer argument %q must appear at most once", key))
		}
		args[key] = entries[0]
	}
	sort.Strings(dropped)
	warnings := make([]string, 0, len(dropped))
	for i, key := range dropped {
		if i == 0 || key != dropped[i-1] {
			warnings = append(warnings, fmt.Sprintf("unsupported viewer argument %q was dropped", key))
		}
	}
	return Link{Host: host, StreamID: viewValues[0], Args: args, Warnings: warnings}, nil
}

// BuildIframeURL builds a deterministic viewer URL with mandatory output flags.
func BuildIframeURL(link Link) (string, error) {
	return BuildIframeURLWithOptions(link, Options{})
}

// BuildIframeURLWithOptions builds a viewer URL using the same additional host
// allow-list options accepted by ParseWithOptions.
func BuildIframeURLWithOptions(link Link, opts Options) (string, error) {
	host := strings.ToLower(link.Host)
	if host == "" {
		host = defaultHost
	}
	if !validHostname(host) || !isAllowedHost(host, opts) {
		return "", fail(CodeHostNotAllowed, "viewer host is not allowed")
	}
	if !validStreamID(link.StreamID) {
		return "", fail(CodeInvalidLink, "invalid stream ID")
	}

	values := url.Values{}
	values.Set("view", link.StreamID)
	for rawKey, value := range link.Args {
		key := strings.ToLower(rawKey)
		if key != "view" {
			if _, ok := viewerArgs[key]; ok {
				if hasUnsafeValue(value) {
					return "", fail(CodeInvalidLink, "query values cannot contain line breaks, fragments, or nested URLs")
				}
				values.Set(key, value)
			}
		}
	}
	values.Set("cleanoutput", "1")
	values.Set("transparent", "1")
	values.Set("noaudio", "1")
	return "https://" + host + "/?" + values.Encode(), nil
}

func normalizeShorthand(input string) string {
	const prefix = "vdo.ninja"
	if len(input) < len(prefix) || !strings.EqualFold(input[:len(prefix)], prefix) {
		return input
	}
	if len(input) == len(prefix) || input[len(prefix)] == '/' || input[len(prefix)] == '?' {
		return "https://" + input
	}
	return input
}

func hasUnsafeValue(value string) bool {
	for depth := 0; depth < 4; depth++ {
		if strings.ContainsAny(value, "\r\n#") || strings.HasPrefix(value, "//") ||
			strings.Contains(value, "://") {
			return true
		}
		parsed, err := url.Parse(value)
		if err == nil && parsed.Scheme != "" {
			return true
		}
		decoded, err := url.QueryUnescape(value)
		if err != nil || decoded == value {
			return false
		}
		value = decoded
	}
	return false
}

func validStreamID(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return false
	}
	return true
}

func validHostname(host string) bool {
	if host == "" || len(host) > 253 || strings.HasSuffix(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-') {
				return false
			}
		}
	}
	return true
}

func isAllowedHost(host string, opts Options) bool {
	allowed := []string{defaultHost}
	allowed = append(allowed, opts.AllowedHosts...)
	allowed = append(allowed, strings.FieldsFunc(os.Getenv(allowedHostsEnv), func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	})...)
	for _, candidate := range allowed {
		candidate = strings.ToLower(strings.TrimSpace(candidate))
		if validHostname(candidate) && host == candidate {
			return true
		}
	}
	return false
}
