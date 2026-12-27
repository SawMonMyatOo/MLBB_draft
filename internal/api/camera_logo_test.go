package api

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCameraFeedBindingSwapAndStatus(t *testing.T) {
	env := newTestEnv(t, "", 5)
	readCameraSlots := func() map[string]any {
		t.Helper()
		resp, body := doReq(t, http.MethodGet, env.ts.URL+"/api/frame", "", "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("get frame: status=%d body=%s", resp.StatusCode, body)
		}
		var payload struct {
			Cameras map[string]any `json:"cameras"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatal(err)
		}
		return payload.Cameras["slots"].(map[string]any)
	}
	create := func(name, link string) string {
		t.Helper()
		resp, body := doJSON(t, http.MethodPost, env.ts.URL+"/api/cameras/feeds", "", map[string]any{
			"name": name, "link": link,
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create feed: status=%d body=%s", resp.StatusCode, body)
		}
		var result struct {
			FeedID string `json:"feedId"`
		}
		if err := json.Unmarshal(body, &result); err != nil || result.FeedID == "" {
			t.Fatalf("create feed response: %s (%v)", body, err)
		}
		return result.FeedID
	}
	blueID := create("Blue camera", "blue-stream")
	redID := create("Red camera", "red-stream")

	for _, update := range []struct {
		side string
		id   string
	}{{"blue", blueID}, {"red", redID}} {
		resp, body := doJSON(t, http.MethodPatch, env.ts.URL+"/api/teams/"+update.side, "", map[string]any{"cameraFeedId": update.id})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("bind %s feed: status=%d body=%s", update.side, resp.StatusCode, body)
		}
	}
	resp, body := doJSON(t, http.MethodPost, env.ts.URL+"/api/cameras/show", "", map[string]any{"sides": []string{"left", "right"}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("show cameras: status=%d body=%s", resp.StatusCode, body)
	}
	slots := readCameraSlots()
	if slots["left"].(map[string]any)["feed"].(map[string]any)["id"] != blueID ||
		slots["right"].(map[string]any)["feed"].(map[string]any)["id"] != redID {
		t.Fatalf("follow-team slots resolved incorrectly: %#v", slots)
	}

	resp, body = doJSON(t, http.MethodPost, env.ts.URL+"/api/cameras/swap", "", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("swap cameras: status=%d body=%s", resp.StatusCode, body)
	}
	slots = readCameraSlots()
	if slots["left"].(map[string]any)["feed"].(map[string]any)["id"] != redID ||
		slots["right"].(map[string]any)["feed"].(map[string]any)["id"] != blueID {
		t.Fatalf("swapped slots resolved incorrectly: %#v", slots)
	}

	resp, body = doJSON(t, http.MethodPost, env.ts.URL+"/api/cameras/status", "", map[string]any{
		"feedId": blueID, "state": "live", "ts": time.Now().UnixMilli(),
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("camera status: status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = doJSON(t, http.MethodPost, env.ts.URL+"/api/cameras/status", "", map[string]any{
		"feedId": blueID, "state": "live", "ts": time.Now().UnixMilli(),
	})
	expectError(t, resp, body, http.StatusTooManyRequests, "RATE_LIMITED")

	resp, body = doReq(t, http.MethodDelete, env.ts.URL+"/api/cameras/feeds/"+blueID, "", "", nil)
	expectError(t, resp, body, http.StatusConflict, "FEED_IN_USE")
}

func TestCameraParsePreservesRoomPathPublisherLink(t *testing.T) {
	env := newTestEnv(t, "", 5)
	resp, body := doJSON(t, http.MethodPost, env.ts.URL+"/api/cameras/feeds/parse", "", map[string]any{
		"link": "https://vdo.ninja/view?push=mMq7P8z",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("parse room-path publisher link: status=%d body=%s", resp.StatusCode, body)
	}
	var result struct {
		Host      string `json:"host"`
		StreamID  string `json:"streamId"`
		IframeURL string `json:"iframeUrl"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	if result.Host != "vdo.ninja" || result.StreamID != "mMq7P8z" ||
		!strings.Contains(result.IframeURL, "room=view") || !strings.Contains(result.IframeURL, "view=mMq7P8z") ||
		!strings.Contains(result.IframeURL, "solo=1") {
		t.Fatalf("room-path publisher link was not converted to its matching viewer: %#v", result)
	}
}

func TestSoloViewerLinkUsesConfiguredDefaultRoom(t *testing.T) {
	env := newTestEnv(t, "", 5)
	payload := map[string]any{
		"name": "Room camera",
		"link": "https://vdo.ninja/?view=mMq7P8z",
		"room": "view",
	}
	resp, body := doJSON(t, http.MethodPost, env.ts.URL+"/api/cameras/feeds/parse", "", payload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("parse solo viewer link: status=%d body=%s", resp.StatusCode, body)
	}
	var parsed struct {
		IframeURL string `json:"iframeUrl"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(parsed.IframeURL, "room=view") || !strings.Contains(parsed.IframeURL, "view=mMq7P8z") ||
		!strings.Contains(parsed.IframeURL, "solo=1") {
		t.Fatalf("solo viewer URL did not receive configured room: %q", parsed.IframeURL)
	}

	resp, body = doJSON(t, http.MethodPost, env.ts.URL+"/api/cameras/feeds", "", payload)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("save solo viewer feed: status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = doReq(t, http.MethodGet, env.ts.URL+"/api/cameras", "", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get camera feeds: status=%d body=%s", resp.StatusCode, body)
	}
	var config struct {
		Feeds []struct {
			Room string `json:"room"`
		} `json:"feeds"`
	}
	if err := json.Unmarshal(body, &config); err != nil {
		t.Fatal(err)
	}
	if len(config.Feeds) != 1 || config.Feeds[0].Room != "view" {
		t.Fatalf("saved feed room = %#v; want view", config.Feeds)
	}
}

func TestCameraFitAndFrameLogoUpload(t *testing.T) {
	env := newTestEnv(t, "", 5)
	resp, body := doJSON(t, http.MethodPost, env.ts.URL+"/api/frame/cameras/fit", "", map[string]any{
		"elementId": "camera.blue", "aspect": "4:3",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("fit camera: status=%d body=%s", resp.StatusCode, body)
	}
	profile, _, err := env.svc.FrameWorking("")
	if err != nil {
		t.Fatal(err)
	}
	var cameraFound bool
	for _, element := range profile.Elements {
		if element.ID == "camera.blue" {
			cameraFound = true
			if element.W/element.H < 1.32 || element.W/element.H > 1.34 {
				t.Fatalf("fit aspect = %v, want 4:3", element.W/element.H)
			}
			if element.X < 0 || element.Y < 752 || element.X+element.W > 390 || element.Y+element.H > 976 {
				t.Fatalf("camera is outside its zone: %+v", element)
			}
		}
	}
	if !cameraFound {
		t.Fatal("camera.blue missing from working profile")
	}

	var multipartBody bytes.Buffer
	writer := multipart.NewWriter(&multipartBody)
	file, err := writer.CreateFormFile("file", "center.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(pngBytes(t, 32, 32, 255)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	resp, body = doReq(t, http.MethodPost, env.ts.URL+"/api/frame/logo/upload", "", writer.FormDataContentType(), &multipartBody)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload center logo: status=%d body=%s", resp.StatusCode, body)
	}
	var result struct {
		Logo struct {
			Logos FrameLogoState `json:"logos"`
			Items []MediaItem    `json:"items"`
		} `json:"logo"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Logo.Logos.Items) != 1 || len(result.Logo.Items) != 1 {
		t.Fatalf("uploaded logo not configured: %s", body)
	}
	resp, body = doReq(t, http.MethodGet, env.ts.URL+"/api/frame", "", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get frame after logo upload: status=%d body=%s", resp.StatusCode, body)
	}
	var framePayload struct {
		Profile struct {
			Elements []struct {
				ID      string `json:"id"`
				Visible bool   `json:"visible"`
			} `json:"elements"`
		} `json:"profile"`
		Media map[string]struct {
			URL string `json:"url"`
		} `json:"media"`
	}
	if err := json.Unmarshal(body, &framePayload); err != nil {
		t.Fatal(err)
	}
	var centerLogoPresent bool
	for _, element := range framePayload.Profile.Elements {
		if element.ID == "logo.center" {
			centerLogoPresent = element.Visible
			break
		}
	}
	logoID := result.Logo.Logos.Items[0]
	if !centerLogoPresent || framePayload.Media[logoID].URL == "" {
		t.Fatalf("uploaded logo not resolved for /frame: elementVisible=%t media=%#v", centerLogoPresent, framePayload.Media[logoID])
	}
	resp, body = doJSON(t, http.MethodPost, env.ts.URL+"/api/frame/logo/hide", "", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hide center logo: status=%d body=%s", resp.StatusCode, body)
	}
	config := env.svc.FrameLogoConfig()
	if config["logos"].(FrameLogoState).Visible {
		t.Fatal("logo visibility did not persist as hidden")
	}
	secondLogo, err := env.svc.AddMediaFile("season", "second.png", pngBytes(t, 24, 24, 255), []string{"center-logo"})
	if err != nil {
		t.Fatal(err)
	}
	items := append([]string(nil), config["logos"].(FrameLogoState).Items...)
	items = append(items, secondLogo.ID)
	mode, interval, activeIndex, visible := "rotate", 3, 0, true
	if err := env.svc.FrameLogoUpdate(frameLogoUpdate{
		Items: &items, Mode: &mode, IntervalSec: &interval, ActiveIndex: &activeIndex, Visible: &visible,
	}); err != nil {
		t.Fatal(err)
	}
	env.svc.tickFrameLogo(time.Now().Add(4 * time.Second))
	if got := env.svc.FrameLogoConfig()["logos"].(FrameLogoState).ActiveIndex; got != 1 {
		t.Fatalf("rotation active index = %d, want 1", got)
	}

	var invalidUpload bytes.Buffer
	badWriter := multipart.NewWriter(&invalidUpload)
	badFile, err := badWriter.CreateFormFile("file", "not-image.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := badFile.Write([]byte("not an image")); err != nil {
		t.Fatal(err)
	}
	if err := badWriter.Close(); err != nil {
		t.Fatal(err)
	}
	resp, body = doReq(t, http.MethodPost, env.ts.URL+"/api/frame/logo/upload", "", badWriter.FormDataContentType(), &invalidUpload)
	expectError(t, resp, body, http.StatusUnsupportedMediaType, "NOT_AN_IMAGE")
}

func TestFrameCSPAllowsOnlyConfiguredCameraHost(t *testing.T) {
	env := newTestEnv(t, "", 5)
	for _, path := range []struct {
		path string
		want string
	}{
		{"/frame", "frame-src https://vdo.ninja"},
		{"/display", "frame-src 'none'"},
	} {
		resp, body := doReq(t, http.MethodGet, env.ts.URL+path.path, "", "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status=%d body=%s", path.path, resp.StatusCode, body)
		}
		if got := resp.Header.Get("Content-Security-Policy"); !strings.Contains(got, path.want) {
			t.Errorf("GET %s CSP = %q, want it to contain %q", path.path, got, path.want)
		}
	}
}

func TestAdminCSPAllowsSameOriginLivePreviews(t *testing.T) {
	env := newTestEnv(t, "", 5)
	for _, path := range []struct {
		path string
		want string
	}{
		{"/", "frame-src 'self' https://vdo.ninja"},
		{"/control", "frame-src 'none'"},
	} {
		resp, body := doReq(t, http.MethodGet, env.ts.URL+path.path, "", "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status=%d body=%s", path.path, resp.StatusCode, body)
		}
		if got := resp.Header.Get("Content-Security-Policy"); !strings.Contains(got, path.want) {
			t.Errorf("GET %s CSP = %q, want it to contain %q", path.path, got, path.want)
		}
	}
}
