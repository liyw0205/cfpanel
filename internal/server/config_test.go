package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"

	"github.com/liyw0205/cfpanel/internal/panelupdate"
)

func TestSavedUpdateChannelIsAppliedWithoutPanelRestart(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	for _, channel := range []string{"stable", "prerelease", "auto"} {
		c := a.PublicConfig()
		c.Update.Channel = channel
		c.Update.CheckIntervalHours = 12
		c.Cloudflared.CheckIntervalHours = 6
		c.TunnelDefaults.OriginURL = "https://[::1]:8443"
		c.TunnelDefaults.Protocol = "http2"
		c.Runtime.AutoStartDefault = true
		body, _ := json.Marshal(c)
		w := call(s, http.MethodPatch, "/api/config", string(body), cookie, csrf, "")
		if w.Code != 200 {
			t.Fatalf("save %s: HTTP %d %s", channel, w.Code, w.Body)
		}
		if actual := a.Updater.UpdateChannel(); actual != channel {
			t.Fatalf("saved channel %s not applied: %s", channel, actual)
		}
		if got := a.Config(); got.Update.Channel != channel || got.Revision != c.Revision+1 || got.TunnelDefaults.OriginURL != c.TunnelDefaults.OriginURL || !got.Runtime.AutoStartDefault {
			t.Fatalf("saved defaults not retained: %+v", got)
		}
		if w := call(s, http.MethodPatch, "/api/config", string(body), cookie, csrf, ""); w.Code != 409 {
			t.Fatalf("stale revision accepted: HTTP %d", w.Code)
		}
	}
	c := a.PublicConfig()
	c.Update.Channel = "invalid"
	body, _ := json.Marshal(c)
	if w := call(s, http.MethodPatch, "/api/config", string(body), cookie, csrf, ""); w.Code != 400 {
		t.Fatalf("invalid channel accepted: HTTP %d", w.Code)
	}
	if a.Updater.UpdateChannel() != "auto" || a.Config().Update.Channel != "auto" {
		t.Fatal("rejected configuration changed the live channel")
	}
}

func TestUpdateChannelChangeErrorContract(t *testing.T) {
	w := httptest.NewRecorder()
	errorResponse(w, panelupdate.ErrChannelChanged)
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusConflict || body.Error.Code != "update_channel_changed" {
		t.Fatalf("channel change contract: HTTP %d %s (%v)", w.Code, w.Body, err)
	}
}

func TestPanelServiceStatusIsReadOnlyAndToggleRequiresInstalledService(t *testing.T) {
	_, s, cookie, csrf := testServer(t)
	status := call(s, http.MethodGet, "/api/panel-service", "", cookie, "", "")
	if status.Code != http.StatusOK || !json.Valid(status.Body.Bytes()) {
		t.Fatalf("panel-service status: HTTP %d %s", status.Code, status.Body)
	}
	var current struct {
		Supported bool `json:"supported"`
		Installed bool `json:"installed"`
	}
	if err := json.Unmarshal(status.Body.Bytes(), &current); err != nil || current.Supported != (runtime.GOOS == "linux") || current.Installed {
		t.Fatalf("unexpected unregistered Linux service status: %+v, %v", current, err)
	}
	if unauthenticated := call(s, http.MethodPatch, "/api/panel-service", `{"enabled":false}`, nil, "", "http://panel.test"); unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated service toggle: HTTP %d", unauthenticated.Code)
	}
	response := call(s, http.MethodPatch, "/api/panel-service", `{"enabled":true}`, cookie, csrf, "http://panel.test")
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unregistered service toggle: HTTP %d %s", response.Code, response.Body)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &current); err != nil || current.Installed {
		t.Fatalf("unregistered toggle changed service state: %+v, %v", current, err)
	}
}
