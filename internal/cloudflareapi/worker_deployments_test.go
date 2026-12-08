package cloudflareapi

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkerDeploymentValidation(t *testing.T) {
	for _, items := range [][]WorkerTraffic{
		nil, {{VersionID: "one", Percentage: 99}}, {{VersionID: "../other", Percentage: 100}},
		{{VersionID: "one", Percentage: 50}, {VersionID: "one", Percentage: 50}},
		{{VersionID: "one", Percentage: math.NaN()}}, {{VersionID: "one", Percentage: math.Inf(1)}},
		{{VersionID: "one", Percentage: -1}, {VersionID: "two", Percentage: 101}},
	} {
		if ValidWorkerTraffic(items) {
			t.Fatal("invalid traffic accepted", items)
		}
	}
	if !ValidWorkerTraffic([]WorkerTraffic{{VersionID: "one", Percentage: 25.5}, {VersionID: "two", Percentage: 74.5}}) {
		t.Fatal("valid split traffic rejected")
	}
	result := any(map[string]any{"deployments": []any{}})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	client := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
	accountID := strings.Repeat("a", 32)
	for _, value := range []any{nil, map[string]any{}, map[string]any{"deployments": nil}, map[string]any{"deployments": []any{map[string]any{"id": "one", "versions": []any{}}}}, map[string]any{"deployments": []WorkerDeployment{{ID: "one", Versions: []WorkerTraffic{{VersionID: "version", Percentage: 100}}}, {ID: "one", Versions: []WorkerTraffic{{VersionID: "version", Percentage: 100}}}}}} {
		result = value
		if _, err := client.WorkerDeployments(context.Background(), "fixture", accountID, "fixture"); err == nil {
			t.Fatal("incomplete or duplicate deployment list accepted", value)
		}
	}
	result = map[string]any{"deployments": []any{}}
	if items, err := client.WorkerDeployments(context.Background(), "fixture", accountID, "fixture"); err != nil || items == nil {
		t.Fatal("empty history rejected", err)
	}
	result = map[string]any{"id": "different-version", "resources": map[string]string{"secret": "do-not-return"}}
	if _, err := client.WorkerVersion(context.Background(), "fixture", accountID, "fixture", "target"); err == nil {
		t.Fatal("mismatched version identity accepted")
	}
}
