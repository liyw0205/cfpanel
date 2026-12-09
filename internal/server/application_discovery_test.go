package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestFullGlobalTokenKeepsPagesAndDiscoversExistingWorkers(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	identity := strings.Repeat("a", 32)
	pagesRead, workerRead := 0, 0
	failWorker := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer full-scope-fixture" {
			t.Error("wrong credential or remote mutation")
		}
		var result any = []any{}
		switch r.URL.Path {
		case "/zones":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result, "result_info": map[string]int{"page": 1, "per_page": cloudflared.DNSZonePageSize, "total_pages": 1, "total_count": 0}})
			return
		case "/accounts/" + identity + "/workers/scripts":
			// The legacy index may be empty while the current index has applications.
			if failWorker {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000}]}`))
				return
			}
		case "/accounts/" + identity + "/workers/workers":
			workerRead++
			if failWorker {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"full-scope-fixture"}]}`))
				return
			}
			result = []any{map[string]string{"id": strings.Repeat("b", 32), "name": "old-worker"}, map[string]string{"id": strings.Repeat("c", 32), "name": "current-worker"}}
		case "/accounts/" + identity + "/pages/projects":
			pagesRead++
			if r.URL.Query().Get("per_page") != "10" {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":1000}]}`))
				return
			}
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			projects := []any{}
			for i := (page - 1) * 10; i < page*10 && i < 21; i++ {
				projects = append(projects, map[string]string{"name": fmt.Sprintf("existing-page-%02d", i), "created_on": "2026-01-01T00:00:00Z"})
			}
			result = projects
		default:
			t.Error("unexpected request", r.URL.Path)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	a.Accounts.Account("legacy").DNSAPIBase = upstream.URL
	request := func(method, path, body string) tasks.Task {
		t.Helper()
		response := call(s, method, path, body, cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("request: %d %s", response.Code, response.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(response.Body.Bytes(), &task)
		return waitForTask(t, a.Tasks, task.ID)
	}
	task := request("PUT", "/api/apps/token", `{"profileId":"legacy","accountId":"`+identity+`","token":"full-scope-fixture","revision":0,"services":["dns","pages","workers"]}`)
	if task.State != "succeeded" || task.Result["saved"] != true {
		t.Fatalf("full scope Token rejected: %+v", task)
	}
	global, err := cloudflareapi.ReadGlobalToken(a.Store)
	if err != nil || global.Services == nil || strings.Join(*global.Services, ",") != "dns,pages,workers" || pagesRead != 3 {
		t.Fatal("Pages scope was removed or pages not fully verified", err, pagesRead)
	}
	accounts, err := a.Apps.ListAccounts()
	if err != nil || len(accounts) != 1 || !accounts[0].Tokens["pages"].Configured || accounts[0].Tokens["pages"].Source != "global" {
		t.Fatal("Pages cannot use the saved global Token", err)
	}
	for _, provider := range []string{"workers", "pages"} {
		task := request("POST", "/api/apps/accounts/legacy/refresh", `{"provider":"`+provider+`","automatic":false}`)
		if task.State != "succeeded" {
			t.Fatalf("refresh %s failed: %+v", provider, task)
		}
		response := call(s, "GET", "/api/apps/accounts/legacy/applications?provider="+provider, "", cookie, csrf, "")
		var snapshot apps.Snapshot
		_ = json.Unmarshal(response.Body.Bytes(), &snapshot)
		expected := 2
		if provider == "pages" {
			expected = 21
		}
		if response.Code != 200 || len(snapshot.Items) != expected || snapshot.CacheMiss || snapshot.Stale {
			t.Fatalf("%s list incomplete: %d items %s", provider, len(snapshot.Items), response.Body)
		}
		if provider == "workers" && (snapshot.Items[0].Name != "old-worker" || snapshot.Items[1].Name != "current-worker") {
			t.Fatal("Worker IDs were confused with application names")
		}
	}
	if pagesRead != 6 || workerRead != 2 {
		t.Fatal("unexpected pagination or Worker index", pagesRead, workerRead)
	}
	failWorker = true
	failed := request("POST", "/api/apps/accounts/legacy/refresh", `{"provider":"workers","automatic":false}`)
	if failed.State != "failed" || strings.Contains(failed.Error, "full-scope-fixture") {
		t.Fatal("failed index was not recorded safely", failed.State)
	}
	cached, err := a.Apps.Cached("legacy", "workers")
	if err != nil || len(cached.Items) != 2 || cached.CacheMiss {
		t.Fatal("failed refresh erased the previous complete Worker list", err)
	}
	global, err = cloudflareapi.ReadGlobalToken(a.Store)
	if err != nil || global.Revision != 1 || global.Services == nil || strings.Join(*global.Services, ",") != "dns,pages,workers" {
		t.Fatal("refresh changed global Token scopes", err)
	}
}
