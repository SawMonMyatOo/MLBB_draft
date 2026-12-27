package vdo

import (
	"net/url"
	"reflect"
	"testing"
)

func TestParseAcceptedLinks(t *testing.T) {
	tests := []struct {
		name string
		in   string
		host string
		id   string
		args map[string]string
	}{
		{
			name: "bare ID",
			in:   "camera_7-A.1",
			host: "vdo.ninja",
			id:   "camera_7-A.1",
			args: map[string]string{},
		},
		{
			name: "shorthand VDO URL",
			in:   "vdo.ninja/?view=cam-2",
			host: "vdo.ninja",
			id:   "cam-2",
			args: map[string]string{},
		},
		{
			name: "room-path publishing URL",
			in:   "https://vdo.ninja/view?push=mMq7P8z",
			host: "vdo.ninja",
			id:   "mMq7P8z",
			args: map[string]string{"room": "view"},
		},
		{
			name: "viewer URL with optional arguments",
			in:   "https://VDO.NINJA/?view=cam-1&room=final&cover=Blue%20Team&videobitrate=2500",
			host: "vdo.ninja",
			id:   "cam-1",
			args: map[string]string{"room": "final", "cover": "Blue Team", "videobitrate": "2500"},
		},
		{
			name: "documented viewer arguments",
			in:   "https://vdo.ninja/?view=cam&config=abc&room=r&scene=s&password=p&salt=x&audience=live&videobitrate=1200&cover=cover.jpg",
			host: "vdo.ninja",
			id:   "cam",
			args: map[string]string{
				"config": "abc", "room": "r", "scene": "s", "password": "p",
				"salt": "x", "audience": "live", "videobitrate": "1200", "cover": "cover.jpg",
			},
		},
		{
			name: "default HTTPS port",
			in:   "https://vdo.ninja:443/?view=cam",
			host: "vdo.ninja",
			id:   "cam",
			args: map[string]string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(tt.in)
			if err != nil {
				t.Fatal(err)
			}
			if got.Host != tt.host || got.StreamID != tt.id || !reflect.DeepEqual(got.Args, tt.args) {
				t.Fatalf("Parse() = %#v; want host=%q id=%q args=%#v", got, tt.host, tt.id, tt.args)
			}
			if len(got.Warnings) != 0 {
				t.Fatalf("unexpected warnings: %#v", got.Warnings)
			}
		})
	}
}

func TestParseDropsUnsupportedArguments(t *testing.T) {
	got, err := Parse("https://vdo.ninja/?view=cam&novideo=1&zeta=x&alpha=y&label=drop")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`unsupported viewer argument "alpha" was dropped`,
		`unsupported viewer argument "label" was dropped`,
		`unsupported viewer argument "novideo" was dropped`,
		`unsupported viewer argument "zeta" was dropped`,
	}
	if !reflect.DeepEqual(got.Warnings, want) {
		t.Fatalf("warnings = %#v; want %#v", got.Warnings, want)
	}
	if _, ok := got.Args["novideo"]; ok {
		t.Fatal("novideo must not be retained")
	}
}

func TestParseRejectsUnsafeLinks(t *testing.T) {
	tests := []struct {
		name string
		in   string
		code Code
	}{
		{"empty ID", "", CodeInvalidInput},
		{"malformed bare ID", "../cam", CodeInvalidInput},
		{"javascript scheme", "javascript:alert(1)", CodeInvalidScheme},
		{"HTTP scheme", "http://vdo.ninja/?view=cam", CodeInvalidScheme},
		{"untrusted host", "https://vdo.ninja.evil.test/?view=cam", CodeHostNotAllowed},
		{"credential host trick", "https://vdo.ninja@evil.test/?view=cam", CodeInvalidURL},
		{"credentials", "https://user:pass@vdo.ninja/?view=cam", CodeInvalidURL},
		{"nonstandard port", "https://vdo.ninja:8443/?view=cam", CodeInvalidURL},
		{"empty port", "https://vdo.ninja:/?view=cam", CodeInvalidURL},
		{"encoded path", "https://vdo.ninja/%2Fdirector?view=cam", CodeInvalidLink},
		{"director path", "https://vdo.ninja/director?view=cam", CodeDirectorLinkNotAllowed},
		{"director query", "https://vdo.ninja/?director=cam", CodeDirectorLinkNotAllowed},
		{"publishing query", "https://vdo.ninja/?push=cam", CodePushLinkNotAllowed},
		{"publishing path", "https://vdo.ninja/push?view=cam", CodePushLinkNotAllowed},
		{"room-path publishing missing ID", "https://vdo.ninja/view?push=", CodeInvalidLink},
		{"room-path publishing with extra query", "https://vdo.ninja/view?push=cam&room=other", CodeInvalidLink},
		{"room-path publishing with duplicate ID", "https://vdo.ninja/view?push=cam&push=other", CodeInvalidLink},
		{"control query", "https://vdo.ninja/?view=cam&control=1", CodeInvalidLink},
		{"missing view", "https://vdo.ninja/?room=final", CodeInvalidQuery},
		{"duplicate view", "https://vdo.ninja/?view=cam&view=other", CodeInvalidQuery},
		{"case variant duplicate view", "https://vdo.ninja/?view=cam&VIEW=other", CodeInvalidQuery},
		{"bad query escape", "https://vdo.ninja/?view=%ZZ", CodeInvalidQuery},
		{"duplicate retained argument", "https://vdo.ninja/?view=cam&room=a&room=b", CodeInvalidQuery},
		{"fragment", "https://vdo.ninja/?view=cam#push", CodeInvalidLink},
		{"encoded fragment", "https://vdo.ninja/?view=cam&label=hello%23world", CodeInvalidLink},
		{"encoded CR", "https://vdo.ninja/?view=cam&label=hello%0Dworld", CodeInvalidLink},
		{"encoded LF", "https://vdo.ninja/?view=cam&label=hello%0Aworld", CodeInvalidLink},
		{"nested URL", "https://vdo.ninja/?view=cam&config=https%3A%2F%2Fevil.test", CodeInvalidLink},
		{"nested encoded URL", "https://vdo.ninja/?view=cam&config=https%253A%252F%252Fevil.test", CodeInvalidLink},
		{"backslash host trick", "https://vdo.ninja\\@evil.test/?view=cam", CodeInvalidInput},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse(tt.in)
			if err == nil {
				t.Fatal("Parse() succeeded; want error")
			}
			parseErr, ok := err.(*Error)
			if !ok {
				t.Fatalf("error type = %T; want *vdo.Error", err)
			}
			if parseErr.Code != tt.code {
				t.Fatalf("error code = %q; want %q (%v)", parseErr.Code, tt.code, err)
			}
		})
	}
}

func TestStableErrorCodes(t *testing.T) {
	tests := map[Code]string{
		CodeInvalidLink:            "INVALID_LINK",
		CodeHostNotAllowed:         "HOST_NOT_ALLOWED",
		CodePushLinkNotAllowed:     "PUSH_LINK_NOT_ALLOWED",
		CodeDirectorLinkNotAllowed: "DIRECTOR_LINK_NOT_ALLOWED",
	}
	for code, want := range tests {
		if string(code) != want {
			t.Errorf("error code = %q; want %q", code, want)
		}
	}
}

func TestParseAndBuildWithAdditionalAllowedHost(t *testing.T) {
	t.Setenv(allowedHostsEnv, "studio.example, ingest.example")
	opts := Options{AllowedHosts: []string{"custom.example"}}
	got, err := ParseWithOptions("https://custom.example/?view=cam", opts)
	if err != nil {
		t.Fatal(err)
	}
	built, err := BuildIframeURLWithOptions(got, opts)
	if err != nil {
		t.Fatal(err)
	}
	if built != "https://custom.example/?cleanoutput=1&noaudio=1&transparent=1&view=cam" {
		t.Fatalf("BuildIframeURLWithOptions() = %q", built)
	}
	envLink, err := Parse("https://studio.example/?view=cam")
	if err != nil {
		t.Fatal(err)
	}
	if envLink.Host != "studio.example" {
		t.Fatalf("env allow-list host = %q", envLink.Host)
	}
}

func TestBuildIframeURLDeterministicAndSafe(t *testing.T) {
	link := Link{
		Host:     "vdo.ninja",
		StreamID: "cam +/one",
		Args: map[string]string{
			"cover":       "Blue & Gold",
			"room":        "final room",
			"novideo":     "1",
			"cleanoutput": "0",
			"noaudio":     "0",
			"transparent": "0",
			"view":        "other",
		},
	}
	// A constructed Link cannot bypass stream ID validation.
	if _, err := BuildIframeURL(link); err == nil {
		t.Fatal("BuildIframeURL accepted an invalid stream ID")
	}

	link.StreamID = "cam-1"
	got, err := BuildIframeURL(link)
	if err != nil {
		t.Fatal(err)
	}
	want := "https://vdo.ninja/?cleanoutput=1&cover=Blue+%26+Gold&noaudio=1&room=final+room&transparent=1&view=cam-1"
	if got != want {
		t.Fatalf("BuildIframeURL() = %q; want %q", got, want)
	}
	parsed, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := parsed.Query()["novideo"]; exists {
		t.Fatal("iframe URL must never contain novideo")
	}
	for key, wantValue := range map[string]string{
		"cleanoutput": "1", "transparent": "1", "noaudio": "1",
	} {
		if gotValue := parsed.Query().Get(key); gotValue != wantValue {
			t.Errorf("%s = %q; want %q", key, gotValue, wantValue)
		}
	}
}

func TestBuildIframeURLRejectsNestedURLsInArguments(t *testing.T) {
	_, err := BuildIframeURL(Link{
		Host:     "vdo.ninja",
		StreamID: "cam",
		Args:     map[string]string{"config": "https://evil.test"},
	})
	if err == nil {
		t.Fatal("BuildIframeURL accepted a nested URL")
	}
	parseErr, ok := err.(*Error)
	if !ok || parseErr.Code != CodeInvalidLink {
		t.Fatalf("error = %#v; want INVALID_LINK", err)
	}
}

func TestBuildIframeURLRejectsUnallowedHost(t *testing.T) {
	_, err := BuildIframeURL(Link{Host: "evil.example", StreamID: "cam"})
	if err == nil {
		t.Fatal("BuildIframeURL accepted an unallowed host")
	}
	parseErr, ok := err.(*Error)
	if !ok || parseErr.Code != CodeHostNotAllowed {
		t.Fatalf("error = %#v; want host-not-allowed *Error", err)
	}
}
