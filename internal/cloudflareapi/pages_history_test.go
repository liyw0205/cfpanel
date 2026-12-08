package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPagesDeploymentHistoryProtocol(t *testing.T) {
	mode := "normal"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("unexpected authorization or mutation")
		}
		if strings.HasSuffix(r.URL.Path, "/history/logs") {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"data": []map[string]string{{"ts": "2026-12-08T01:00:00Z", "line": "build completed"}}, "total": 1, "includes_container_logs": true}})
			return
		}
		if r.URL.Query().Get("env") != "preview" || r.URL.Query().Get("page") != "2" || r.URL.Query().Get("per_page") != "20" {
			t.Error("incorrect pagination/filter", r.URL)
		}
		items := []map[string]any{{"id": "deploy-1", "environment": "preview", "url": "https://fixture.pages.dev", "latest_stage": map[string]string{"name": "build", "status": "active"}}}
		info := map[string]int{"page": 2, "per_page": 20, "total_pages": 3, "total_count": 41}
		switch mode {
		case "wrong-page":
			info["page"] = 1
		case "wrong-environment":
			items[0]["environment"] = "production"
		case "duplicate":
			items = append(items, items[0])
		case "unsafe-url":
			items[0]["url"] = "https://user:password@example.test/"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items, "result_info": info})
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	account := strings.Repeat("a", 32)
	page, err := client.ListPagesDeployments(context.Background(), "fixture-token", account, "fixture", "preview", 2)
	if err != nil || !page.HasNext || len(page.Items) != 1 || page.Items[0].URL == "" {
		t.Fatal("history not read", page, err)
	}
	for _, value := range []string{"wrong-page", "wrong-environment", "duplicate"} {
		mode = value
		if _, err := client.ListPagesDeployments(context.Background(), "fixture-token", account, "fixture", "preview", 2); err == nil {
			t.Fatal("malformed history accepted", value)
		}
	}
	mode = "unsafe-url"
	page, err = client.ListPagesDeployments(context.Background(), "fixture-token", account, "fixture", "preview", 2)
	if err != nil || page.Items[0].URL != "" {
		t.Fatal("unsafe deployment URL retained")
	}
	logs, err := client.ReadPagesDeploymentLogs(context.Background(), "fixture-token", account, "fixture", "deploy-1")
	if err != nil || len(logs.Data) != 1 || !logs.IncludesContainerLogs {
		t.Fatal("logs not read", logs, err)
	}
}

func TestPagesLogsAreRedactedAndBounded(t *testing.T) {
	configs, _ := json.Marshal(map[string]any{"production": map[string]any{"env_vars": map[string]any{"SECRET": map[string]string{"type": "secret_text", "value": "fixture-secret"}}}, "preview": map[string]any{}})
	build, _ := json.Marshal(map[string]any{"web_analytics_token": "fixture-analytics", "future_extension": true})
	project := PagesProject{raw: map[string]json.RawMessage{"deployment_configs": configs, "build_config": build}}
	logs := PagesDeploymentLogs{Data: []PagesLogLine{{Line: "fixture-token fixture-secret fixture-analytics <script>"}, {Line: strings.Repeat("x", 20<<10)}}, Total: 2}
	result := SanitizePagesLogs(project, "fixture-token", logs)
	if !result.Truncated || len(result.Data[1].Line) != 16<<10 || strings.Contains(result.Data[0].Line, "fixture-") || !strings.Contains(result.Data[0].Line, "<script>") {
		t.Fatal("private logs not sanitized/bounded", result.Data[0])
	}
	if logs.Data[0].Line != "fixture-token fixture-secret fixture-analytics <script>" {
		t.Fatal("sanitizer modified original log")
	}
}
