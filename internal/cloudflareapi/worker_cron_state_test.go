package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkerCronStateOpaqueFingerprintAndUnknownSafety(t *testing.T) {
	for _, mode := range []string{"normal", "unknown", "empty", "unknown-empty"} {
		t.Run(mode, func(t *testing.T) {
			reads, writes := 0, 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					writes++
					w.WriteHeader(400)
					return
				}
				reads++
				first, second := map[string]any{"cron": "0 0 * * *"}, map[string]any{"cron": "0 12 * * *"}
				if mode == "unknown" {
					first["future_secret"] = "private-fixture-" + string(rune('a'+reads))
				}
				items := []any{first, second}
				if reads%2 == 0 {
					items = []any{second, first}
				}
				if strings.Contains(mode, "empty") {
					items = []any{}
				}
				result := map[string]any{"schedules": items}
				if mode == "unknown-empty" {
					result["future_setting"] = true
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
			}))
			defer upstream.Close()
			client := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
			first, err := client.ReadWorkerCronState(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture")
			if err != nil {
				t.Fatal(err)
			}
			second, err := client.ReadWorkerCronState(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture")
			if err != nil || second.Items == nil || first.Fingerprint == "" || (first.Fingerprint == second.Fingerprint) != (mode != "unknown") || second.Editable != !strings.HasPrefix(mode, "unknown") || writes != 0 || reads != 2 {
				t.Fatal("opaque fingerprint lost unknown fields, order or read-only state", first, second, err)
			}
			public, _ := json.Marshal(second)
			if strings.Contains(string(public), "private-fixture") || strings.Contains(string(public), "future_secret") {
				t.Fatal("unknown fields exposed")
			}
		})
	}
}
