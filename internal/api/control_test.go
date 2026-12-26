package api

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestControlPageRouteAndTokenProtection covers GET /control and
// /control.html: the quick operator page is served like the admin panel and is
// protected by the admin token when one is configured.
func TestControlPageRouteAndTokenProtection(t *testing.T) {
	env := newTestEnv(t, "s3cr3t", 0)
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	for _, path := range []string{"/control", "/control.html"} {
		resp, err := noRedirect.Get(env.ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/login" {
			t.Fatalf("GET %s unauthenticated = %d loc=%q", path, resp.StatusCode, resp.Header.Get("Location"))
		}
		req, _ := http.NewRequest(http.MethodGet, env.ts.URL+path, nil)
		req.Header.Set("Authorization", "Bearer s3cr3t")
		resp, err = noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s with bearer = %d", path, resp.StatusCode)
		}
		for _, want := range []string{"ctlHeadsBlue", "ctlLineupRows", "/static/control.js"} {
			if !strings.Contains(string(body), want) {
				t.Errorf("GET %s response is missing %q", path, want)
			}
		}
	}

	// Without a configured token the page is open like "/".
	open := newTestEnv(t, "", 0)
	resp, err := noRedirect.Get(open.ts.URL + "/control")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /control without token = %d", resp.StatusCode)
	}
}
