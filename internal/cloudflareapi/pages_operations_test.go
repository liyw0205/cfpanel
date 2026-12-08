package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPagesOperationProtocol(t *testing.T) {
	account := strings.Repeat("a", 32)
	mode, calls := "trigger", 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("unexpected method or credential")
		}
		want := "/accounts/" + account + "/pages/projects/fixture/deployments"
		if mode != "trigger" {
			want += "/previous/" + mode
			if r.ContentLength > 0 {
				t.Error("retry or rollback sent unexpected body")
			}
		} else {
			if err := r.ParseMultipartForm(4096); err != nil || r.FormValue("branch") != "main" || len(r.MultipartForm.Value) != 1 || len(r.MultipartForm.File) != 0 {
				t.Error("Git trigger uploaded artifacts or config", err)
			}
		}
		if r.URL.Path != want {
			t.Error("incorrect operation path", r.URL.Path)
		}
		deploymentID := "new-deployment"
		if mode == "rollback" {
			deploymentID = "previous"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"id": deploymentID, "environment": "production", "deployment_trigger": map[string]any{"metadata": map[string]string{"branch": "main"}}}})
	}))
	defer server.Close()
	client := New()
	client.BaseURL = server.URL
	for _, action := range []string{"trigger", "retry", "rollback"} {
		mode = action
		target := "previous"
		if action == "trigger" {
			target = ""
		}
		if _, err := client.OperatePagesDeployment(context.Background(), "fixture-token", account, "fixture", action, target, "main"); err != nil {
			t.Fatal(action, err)
		}
	}
	for _, action := range []string{"cancel", "delete", "unknown"} {
		if _, err := client.OperatePagesDeployment(context.Background(), "fixture-token", account, "fixture", action, "previous", "main"); err == nil {
			t.Fatal("unsupported mutation accepted")
		}
	}
	if calls != 3 {
		t.Fatal("invalid operation reached upstream")
	}
}

func TestPagesOperationResponsesDoNotReplay(t *testing.T) {
	for _, test := range []struct {
		name, action, id, environment, branch string
		status                                int
		valid                                 bool
	}{
		{"retry can retain its ID", "retry", "previous", "preview", "feature", 200, true},
		{"wrong branch", "retry", "new-deployment", "preview", "other", 200, false},
		{"invalid environment", "trigger", "new-deployment", "unknown", "feature", 200, false},
		{"invalid ID", "trigger", "", "preview", "feature", 200, false},
		{"wrong rollback target", "rollback", "different", "production", "main", 200, false},
		{"ambiguous server error", "retry", "previous", "preview", "feature", 503, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(test.status)
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"id": test.id, "environment": test.environment, "deployment_trigger": map[string]any{"metadata": map[string]string{"branch": test.branch}}}})
			}))
			defer server.Close()
			client := New()
			client.BaseURL = server.URL
			target, branch := "previous", "feature"
			if test.action == "trigger" {
				target = ""
			}
			if test.action == "rollback" {
				branch = "main"
			}
			_, err := client.OperatePagesDeployment(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", test.action, target, branch)
			if (err == nil) != test.valid || calls != 1 {
				t.Fatal("unexpected response acceptance or mutation replay", err, calls)
			}
		})
	}
}
