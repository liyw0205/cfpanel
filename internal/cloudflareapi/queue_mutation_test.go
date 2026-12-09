package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQueueSettingsFingerprintAndSafePatch(t *testing.T) {
	var a, b, extended Queue
	base := `{"queue_id":"` + strings.Repeat("b", 32) + `","queue_name":"jobs","settings":%s}`
	decode := func(settings string, queue *Queue) {
		t.Helper()
		raw := strings.Replace(base, "%s", settings, 1)
		if json.Unmarshal([]byte(raw), queue) != nil {
			t.Fatal("decode")
		}
	}
	decode(`{"delivery_delay":0,"delivery_paused":false,"message_retention_period":60}`, &a)
	decode(`{"message_retention_period":60,"delivery_paused":false,"delivery_delay":0}`, &b)
	decode(`{"delivery_delay":0,"future_secret":"never-forward"}`, &extended)
	if a.Fingerprint != b.Fingerprint || !a.SettingsEditable || extended.SettingsEditable || a.Fingerprint == extended.Fingerprint {
		t.Fatal("fingerprint or extension guard")
	}
	data, _ := json.Marshal(extended)
	if strings.Contains(string(data), "never-forward") {
		t.Fatal("unknown settings leaked")
	}
	for _, settings := range []string{`null`, `{}`, `{"delivery_delay":null}`, `{"message_retention_period":59}`} {
		decode(settings, &extended)
		if settings != `{}` && extended.SettingsEditable {
			t.Fatal("invalid settings editable")
		}
	}
	delay, retention, paused := 0, 60, false
	settings := QueueSettings{DeliveryDelay: &delay, DeliveryPaused: &paused, MessageRetentionPeriod: &retention}
	if !ValidQueueSettings(settings) || !QueueSettingsMatch(a.Settings, settings) {
		t.Fatal("zero/false lost")
	}
	seen := []string{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method)
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("token")
		}
		var body map[string]json.RawMessage
		if r.Method != "DELETE" && json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("body")
		}
		if r.Method == "PATCH" && (len(body) != 1 || body["settings"] == nil) {
			t.Error("PATCH is not settings-only")
		}
		if r.Method == "POST" {
			_, _ = w.Write([]byte(strings.Replace(base, "%s", `{}`, 1)))
			return
		}
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	if client.UpdateQueueSettings(context.Background(), "fixture", strings.Repeat("a", 32), a.ID, settings) != nil {
		t.Fatal("patch")
	}
	if client.DeleteQueue(context.Background(), "fixture", strings.Repeat("a", 32), a.ID) != nil {
		t.Fatal("delete")
	}
	if len(seen) != 2 || seen[0] != "PATCH" || seen[1] != "DELETE" {
		t.Fatal("wrong methods")
	}
}

func TestQueueReferenceParsersKeepOnlyIdentities(t *testing.T) {
	bindings, err := queueBindings(json.RawMessage(`[{"name":"JOBS","type":"queue","queue_name":"jobs","future":"private"},{"name":"KEY","type":"secret_text","text":"private"}]`))
	if err != nil || len(bindings) != 1 || bindings[0].QueueName != "jobs" {
		t.Fatal("worker queue parsing")
	}
	data, _ := json.Marshal(bindings)
	if strings.Contains(string(data), "private") {
		t.Fatal("secret leaked")
	}
	bindings, err = pagesQueueBindings(json.RawMessage(`{"queue_producers":{"JOBS":{"name":"jobs"}}}`))
	if err != nil || len(bindings) != 1 || bindings[0].QueueName != "jobs" {
		t.Fatal("Pages queue parsing")
	}
	for _, raw := range []string{`null`, `{"queue_producers":null}`, `{"queue_producers":{"JOBS":{}}}`} {
		if _, err := pagesQueueBindings(json.RawMessage(raw)); err == nil {
			t.Fatal("malformed config accepted")
		}
	}
}
