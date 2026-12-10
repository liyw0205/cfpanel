package cloudflareapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkerDiscoveryIncludesLegacyScriptsWhenCurrentIndexSucceeds(t *testing.T) {
	for _, empty := range []bool{true, false} {
		t.Run(map[bool]string{true: "empty-current", false: "mixed-current"}[empty], func(t *testing.T) {
			accountID := strings.Repeat("a", 32)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fixture-token" {
					t.Error("discovery changed credentials or mutated resources")
				}
				var result any
				switch r.URL.Path {
				case "/accounts/" + accountID + "/workers/workers":
					result = []any{}
					if !empty {
						result = []any{map[string]string{"id": strings.Repeat("b", 32), "name": "modern-worker", "updated_on": "2026-12-10T00:00:00Z"}}
					}
				case "/accounts/" + accountID + "/workers/scripts":
					result = []any{map[string]string{"id": "classic-worker", "tag": "classic-tag", "etag": "classic-etag"}}
					if !empty {
						result = append(result.([]any), map[string]string{"id": "modern-worker", "tag": "modern-tag", "etag": "modern-etag"})
					}
				default:
					t.Error("unexpected endpoint", r.URL.Path)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
			}))
			defer upstream.Close()
			client := New()
			client.BaseURL = upstream.URL
			result, err := client.DiscoverApplicationList(context.Background(), "fixture-token", accountID, "workers")
			want := 2
			if empty {
				want = 1
			}
			if err != nil || len(result.Items) != want || result.Source != "workers+scripts" || result.Limited {
				t.Fatal("legacy applications omitted after successful modern index", result, err)
			}
			if !empty && (result.Items[0].Name != "modern-worker" || result.Items[0].ETag != "modern-etag" || result.Items[0].ModifiedAt != "2026-12-10T00:00:00Z") {
				t.Fatal("merged Worker lost current timestamps or script identity", result.Items)
			}
		})
	}
}

func TestWorkerDiscoveryDoesNotVerifyAnInaccessibleScriptAPI(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/workers/scripts") {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"result":[]}`))
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	_, err := client.DiscoverApplicationList(context.Background(), "fixture-token", strings.Repeat("a", 32), "workers")
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusForbidden {
		t.Fatal("metadata access was presented as usable script access", err)
	}
}

func TestPagesReadAllowsOmittedFunctionsIndicatorWithoutAssumingStatic(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"result":{"id":"project-1","name":"fixture","production_branch":"main","canonical_deployment":{"id":"deployment-1"},"deployment_configs":{"production":{},"preview":{}}}}`))
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	project, err := client.ReadPagesProject(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture")
	if err != nil || project.ID != "project-1" || project.FunctionsKnown || project.HasFunctions {
		t.Fatal("optional capability field blocked the project or assumed safe static overwrite", project, err)
	}
}
