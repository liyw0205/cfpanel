package cloudflareapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDeleteWorkerResponseAndNoReplay(t *testing.T) {
	for _, scenario := range []struct {
		name, body string
		status     int
		ok         bool
	}{
		{"no-content", "", 204, true}, {"empty-ok", "  ", 200, true},
		{"json-ok", `{"success":true}`, 200, true},
		{"invalid-ok", `{"result":{}}`, 200, false},
		{"json-rejected", `{"success":false,"errors":[{"code":10000,"message":"secret-fixture"}]}`, 403, false},
		{"unavailable", "secret-fixture", 503, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "DELETE" || r.URL.Query().Get("force") != "false" || r.Header.Get("Authorization") != "Bearer fixture" {
					t.Error("unexpected deletion request")
				}
				w.WriteHeader(scenario.status)
				_, _ = w.Write([]byte(scenario.body))
			}))
			defer upstream.Close()
			client := New()
			client.BaseURL = upstream.URL
			err := client.DeleteWorker(context.Background(), "fixture", strings.Repeat("a", 32), "fixture-worker")
			if (err == nil) != scenario.ok || calls != 1 || err != nil && strings.Contains(err.Error(), "secret-fixture") {
				t.Fatal("response unsafe or retried", calls, err)
			}
		})
	}
}

func TestWorkerNamespacePages(t *testing.T) {
	for _, mode := range []string{"complete", "partial", "null", "wrong-page", "cursor", "duplicate"} {
		t.Run(mode, func(t *testing.T) {
			reads := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads++
				if r.Method != "GET" || r.URL.Query().Get("per_page") != "100" || r.URL.Query().Get("script_name") != "" {
					t.Error("wrong namespace query")
				}
				items := []WorkerNamespace{}
				page := 1
				if r.URL.Query().Get("page") == "2" {
					page = 2
				}
				info := PageInfo{Page: page, TotalPages: 2, TotalCount: 2}
				switch mode {
				case "complete":
					items = append(items, WorkerNamespace{ID: fmt.Sprintf("%032x", page), Script: "fixture-worker", Class: "Store"})
				case "partial":
					if page == 1 {
						items = append(items, WorkerNamespace{ID: strings.Repeat("b", 32), Script: "other-worker", Class: "Store"})
					}
				case "null":
					items = nil
				case "wrong-page":
					info.Page = 3
				case "cursor":
					info.Cursor = "unexpected"
				case "duplicate":
					items = append(items, WorkerNamespace{ID: strings.Repeat("b", 32), Script: "fixture-worker", Class: "Store"})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items, "result_info": info})
			}))
			defer upstream.Close()
			client := New()
			client.BaseURL = upstream.URL
			items, err := client.WorkerNamespaces(context.Background(), "fixture", strings.Repeat("a", 32))
			if mode == "complete" {
				if err != nil || len(items) != 2 || reads != 2 {
					t.Fatal(items, reads, err)
				}
			} else if err == nil || items != nil {
				t.Fatal("partial namespace result trusted", items, err)
			}
		})
	}
}
