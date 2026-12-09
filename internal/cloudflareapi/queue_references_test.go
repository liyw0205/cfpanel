package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQueueReferencesIncludeWorkerHistoryAndDeadLetters(t *testing.T) {
	account, id, consumerID := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)
	versionID := "11111111-2222-3333-4444-555555555555"
	mode := "history"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("scan mutated resource")
		}
		var result any
		switch {
		case strings.HasSuffix(r.URL.Path, "/workers/scripts"):
			result = []any{map[string]any{"id": "producer", "modified_on": "2026-12-01T00:00:00Z"}}
		case strings.HasSuffix(r.URL.Path, "/pages/projects"):
			result = []any{}
		case strings.HasSuffix(r.URL.Path, "/settings"):
			result = map[string]any{"bindings": []any{}}
		case strings.HasSuffix(r.URL.Path, "/versions"):
			result = map[string]any{"items": []any{map[string]any{"id": versionID}}}
		case strings.HasSuffix(r.URL.Path, "/versions/"+versionID):
			bindings := []any{}
			if mode == "history" {
				bindings = append(bindings, map[string]any{"name": "JOBS", "type": "queue", "queue_name": "jobs", "private": "never-forward"})
			}
			result = map[string]any{"id": versionID, "resources": map[string]any{"bindings": bindings}}
		case strings.HasSuffix(r.URL.Path, "/queues"):
			result = []any{map[string]any{"queue_id": id, "queue_name": "jobs", "settings": map[string]any{}}}
		case strings.HasSuffix(r.URL.Path, "/consumers"):
			result = []any{}
			if mode == "dead-letter" {
				result = []any{map[string]any{"consumer_id": consumerID, "type": "worker", "dead_letter_queue": "jobs", "settings": map[string]any{}}}
			}
			if mode == "denied" {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"success":false}`))
				return
			}
		default:
			t.Error("unexpected path", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	for _, value := range []string{"history", "dead-letter", "unused", "denied"} {
		mode = value
		scan, err := client.QueueReferences(context.Background(), "fixture", "fixture", "fixture", account, Queue{ID: id, Name: "jobs"})
		if mode == "denied" {
			if err == nil {
				t.Fatal("permission failure accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal(mode, err)
		}
		expected := 0
		if mode != "unused" {
			expected = 1
		}
		if len(scan.References) != expected {
			t.Fatal(mode, scan)
		}
		data, _ := json.Marshal(scan)
		if strings.Contains(string(data), "never-forward") {
			t.Fatal("unknown data leaked")
		}
	}
}

func TestQueueReferencesProtectPagesHistoryAndScanChanges(t *testing.T) {
	account, id := strings.Repeat("a", 32), strings.Repeat("b", 32)
	projectID := "11111111-2222-3333-4444-555555555555"
	for _, mode := range []string{"pages-binding", "pages-history", "pages-unknown-history", "queue-drift", "unused"} {
		t.Run(mode, func(t *testing.T) {
			lists := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("scan performed a mutation")
				}
				var result any
				switch {
				case strings.HasSuffix(r.URL.Path, "/workers/scripts"):
					result = []any{}
				case strings.HasSuffix(r.URL.Path, "/pages/projects"):
					result = []any{map[string]any{"id": projectID, "name": "site"}}
				case strings.HasSuffix(r.URL.Path, "/pages/projects/site"):
					config := map[string]any{}
					if mode == "pages-binding" {
						config["queue_producers"] = map[string]any{"JOBS": map[string]any{"name": "jobs", "private": "never-forward"}}
					}
					result = map[string]any{"id": projectID, "name": "site", "deployment_configs": map[string]any{"production": config, "preview": map[string]any{}}}
				case strings.HasSuffix(r.URL.Path, "/deployments"):
					result = []any{}
					if mode == "pages-history" || mode == "pages-unknown-history" {
						deployment := map[string]any{"id": projectID}
						if mode == "pages-history" {
							deployment["uses_functions"] = true
						}
						result = []any{deployment}
					}
				case strings.HasSuffix(r.URL.Path, "/queues"):
					lists++
					modified := "2026-12-01T00:00:00Z"
					if mode == "queue-drift" && lists > 1 {
						modified = "2026-12-02T00:00:00Z"
					}
					result = []any{map[string]any{"queue_id": id, "queue_name": "jobs", "modified_on": modified, "settings": map[string]any{}}}
				case strings.HasSuffix(r.URL.Path, "/consumers"):
					result = []any{}
				default:
					t.Error("unexpected path", r.URL.Path)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
			}))
			defer upstream.Close()
			client := New()
			client.BaseURL = upstream.URL
			scan, err := client.QueueReferences(context.Background(), "fixture", "fixture", "fixture", account, Queue{ID: id, Name: "jobs"})
			if mode == "queue-drift" {
				if err == nil {
					t.Fatal("queue change during consumer scan accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if mode == "pages-binding" && len(scan.References) != 1 || (mode == "pages-history" || mode == "pages-unknown-history") && len(scan.Blockers) == 0 || mode == "unused" && (len(scan.References) != 0 || len(scan.Blockers) != 0) {
				t.Fatal("Pages reference or history protection failed", scan)
			}
			data, _ := json.Marshal(scan)
			if strings.Contains(string(data), "never-forward") {
				t.Fatal("unrecognized Pages data leaked")
			}
		})
	}
}
