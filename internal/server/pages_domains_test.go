package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestPagesDomainsLifecycleRecoveryAndBackup(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	accountID, name := strings.Repeat("a", 32), "fixture"
	base := "/api/apps/accounts/legacy/pages/" + name
	remote := "/accounts/" + accountID + "/pages/projects"
	file := apps.RecordPath("legacy", "pages", name)
	projectID, mode, effectiveToken := "project-1", "normal", "fixture-global-token"
	listEmpty := false
	writes, reads := 0, 0
	var mu sync.Mutex
	domain := func(id, hostname string) map[string]any {
		return map[string]any{"id": id, "domain_id": "domain-" + id, "name": hostname, "status": "pending", "created_on": "2026-01-01T00:00:00Z", "validation_data": map[string]string{"status": "pending", "error_message": "must-not-leak"}, "verification_data": map[string]string{"status": "pending"}}
	}
	domains := map[string]map[string]any{"old.example.com": domain("old", "old.example.com")}
	project := func() map[string]any {
		return map[string]any{"id": projectID, "name": name, "subdomain": "fixture-unique.pages.dev", "production_branch": "main", "source": map[string]string{"type": "github"}, "uses_functions": true, "domains": []string{"fixture-unique.pages.dev"}, "deployment_configs": map[string]any{"production": map[string]any{"env_vars": map[string]any{"SECRET": map[string]string{"type": "secret_text", "value": "must-not-leak"}}}, "preview": map[string]any{}}}
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+effectiveToken {
			t.Error("incorrect effective token")
		}
		reads++
		var result any
		switch {
		case r.URL.Path == remote && r.Method == "GET":
			result = []any{project()}
			if listEmpty {
				result = []any{}
			}
		case r.URL.Path == remote+"/"+name && r.Method == "GET":
			result = project()
		case r.URL.Path == remote+"/"+name+"/domains" && r.Method == "GET":
			if mode == "read-fails" {
				w.WriteHeader(503)
				return
			}
			items := []any{}
			for _, item := range domains {
				items = append(items, item)
			}
			result = items
		case strings.HasPrefix(r.URL.Path, remote+"/"+name+"/domains") && r.Method != "GET":
			writes++
			data, err := a.Store.Read(file, 64<<10)
			record, parseErr := apps.ParseRecord(file, data)
			if err != nil || parseErr != nil || record.PagesDomainIntent == nil || record.Schema != 9 || a.Config().SchemaVersion != 13 {
				t.Errorf("missing durable intent/schema: %+v %v %v", record, err, parseErr)
			}
			if mode == "reject" {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"must-not-leak"}]}`))
				return
			}
			hostname := strings.TrimPrefix(r.URL.Path, remote+"/"+name+"/domains/")
			if r.Method == "POST" {
				var body map[string]string
				_ = json.NewDecoder(r.Body).Decode(&body)
				if len(body) != 1 {
					t.Error("domain mutation modified unrelated settings")
				}
				hostname = body["name"]
				domains[hostname] = domain("new-"+strings.ReplaceAll(hostname, ".", "-"), hostname)
				result = domains[hostname]
			} else if r.Method == "DELETE" {
				delete(domains, hostname)
				result = map[string]any{}
			} else if r.Method == "PATCH" {
				result = domains[hostname]
			} else {
				t.Error("unexpected method")
			}
			if mode == "lost" || mode == "lost-detach" {
				w.WriteHeader(500)
				_, _ = w.Write([]byte(`{"success":false}`))
				return
			}
			if mode == "accepted-unreadable" {
				mode = "read-fails"
			}
		default:
			t.Errorf("unexpected cloud request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(context.Background(), "legacy", accountID, effectiveToken, "pages", 0, true); err != nil {
		t.Fatal(err)
	}
	refresh := func() apps.PagesSnapshot {
		t.Helper()
		snapshot, err := a.Apps.RefreshPages(context.Background(), "legacy", name)
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	snapshot := refresh()
	if snapshot.Project.Subdomain != "fixture-unique.pages.dev" {
		t.Fatal("incorrect DNS target")
	}
	if _, err := a.Apps.AdoptPages(context.Background(), "legacy", name, snapshot.Project.Fingerprint, false, 0); err != nil {
		t.Fatal(err)
	}
	request := func(path string, body any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, "POST", path, string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("%s: %d %s", path, response.Code, response.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(response.Body.Bytes(), &task)
		return waitForTask(t, a.Tasks, task.ID)
	}
	body := func(hostname string) map[string]any {
		t.Helper()
		snapshot := refresh()
		return map[string]any{"confirmName": name, "confirmHostname": hostname, "hostname": hostname, "revision": snapshot.Record.Revision, "projectFingerprint": snapshot.Project.Fingerprint}
	}
	count := reads
	response := call(s, "GET", base+"/domains", "", cookie, "", "")
	if response.Code != 200 || reads != count {
		t.Fatal("cache GET performed cloud I/O")
	}
	input := body("new.example.com")
	encoded, _ := json.Marshal(input)
	if r := call(s, "POST", base+"/domains/attach", string(encoded), nil, "", ""); r.Code != 401 {
		t.Fatal("missing auth accepted")
	}
	if r := call(s, "POST", base+"/domains/attach", string(encoded), cookie, "", "http://panel.test"); r.Code != 403 {
		t.Fatal("missing CSRF accepted")
	}
	upgrade := a.Apps.BeforePagesDomainWrite
	a.Apps.BeforePagesDomainWrite = func() error { return errors.New("fixture save failed") }
	if task := request(base+"/domains/attach", input); task.State != "failed" || writes != 0 {
		t.Fatal("save failure still wrote cloud", task)
	}
	a.Apps.BeforePagesDomainWrite = upgrade
	if task := request(base+"/domains/attach", input); task.State != "succeeded" || task.Result["activationPending"] != true {
		t.Fatal("pending domain incorrectly failed or claimed active", task)
	}
	if len(domains) != 2 || domains["old.example.com"] == nil {
		t.Fatal("attach replaced existing domain")
	}
	if task := request(base+"/domains/attach", body("new.example.com")); task.State != "failed" || writes != 1 {
		t.Fatal("duplicate domain was rewritten")
	}
	ds, err := a.Apps.RefreshPagesDomains(context.Background(), "legacy", name)
	if err != nil || len(ds.Items) != 2 {
		t.Fatal("domain refresh", err)
	}
	var current cloudflareapi.PagesDomain
	for _, item := range ds.Items {
		if item.Name == "new.example.com" {
			current = item
		}
	}
	input = body(current.Name)
	input["fingerprint"] = current.Fingerprint
	mode = "reject"
	if task := request(base+"/domains/retry", input); task.State != "failed" {
		t.Fatal("rejection accepted", task)
	}
	ds, _ = a.Apps.CachedPagesDomains("legacy", name)
	if ds.Record.PagesDomainIntent != nil {
		t.Fatal("definite rejection retained pending intent")
	}
	mode = "normal"
	input = body(current.Name)
	input["fingerprint"] = current.Fingerprint
	if task := request(base+"/domains/retry", input); task.State != "succeeded" {
		t.Fatal("retry validation", task)
	}
	mode = "accepted-unreadable"
	if task := request(base+"/domains/attach", body("later.example.com")); task.State != "partial" {
		t.Fatal("unreadable acceptance lost", task)
	}
	ds, _ = a.Apps.CachedPagesDomains("legacy", name)
	if ds.Record.PagesDomainIntent == nil || !ds.Record.PagesDomainIntent.Accepted {
		t.Fatal("accepted identity not persisted")
	}
	mode = "normal"
	count = writes
	a.Apps.Invalidate()
	ds, err = a.Apps.RefreshPagesDomains(context.Background(), "legacy", name)
	if err != nil || ds.Record.PagesDomainIntent != nil || writes != count {
		t.Fatal("read-only recovery replayed accepted create", err)
	}
	mode = "lost"
	if task := request(base+"/domains/attach", body("unknown.example.com")); task.State != "partial" || task.Result["verifyRequired"] != true {
		t.Fatal("lost create falsely claimed success", task)
	}
	mode = "normal"
	count = writes
	ds, err = a.Apps.RefreshPagesDomains(context.Background(), "legacy", name)
	if err != nil || ds.Record.PagesDomainIntent == nil {
		t.Fatal("same-name domain claimed without accepted identity", err)
	}
	input = body("unknown.example.com")
	if task := request(base+"/domains/attach", input); task.State != "failed" || writes != count {
		t.Fatal("unknown attach replayed")
	}
	snapshot = refresh()
	if _, err := a.Apps.AdoptPages(context.Background(), "legacy", name, snapshot.Project.Fingerprint, true, snapshot.Record.Revision); !errors.Is(err, apps.ErrPagesDomainPending) {
		t.Fatal("adopt bypassed pending intent", err)
	}
	if err := a.Apps.ForgetPages(context.Background(), "legacy", name, snapshot.Record.Revision); !errors.Is(err, apps.ErrPagesDomainPending) {
		t.Fatal("forget bypassed pending intent", err)
	}
	artifact := cloudflareapi.PagesArtifact{Files: []cloudflareapi.PagesFile{{Name: "index.html", Content: []byte("fixture")}}}
	if task := request(base+"/deploy", map[string]any{"confirmName": name, "fingerprint": snapshot.Project.Fingerprint, "revision": snapshot.Record.Revision, "environment": "production", "branch": "main", "artifact": artifact}); task.State != "failed" || writes != count {
		t.Fatal("deploy bypassed domain lock", task)
	}
	// Even a failed deployment whose project was removed must retain its domain intent.
	snapshot.Record.Status = "failed"
	if err := a.Store.WriteJSON(file, snapshot.Record); err != nil {
		t.Fatal(err)
	}
	listEmpty = true
	if task := request("/api/apps/accounts/legacy/pages", map[string]any{"name": name, "confirmName": name, "productionBranch": "main"}); task.State != "failed" || !strings.Contains(task.Error, apps.ErrPagesDomainPending.Error()) || writes != count {
		t.Fatal("new project bypassed pending domain intent", task)
	}
	listEmpty = false
	snapshot.Record.Status = "ready"
	if err := a.Store.WriteJSON(file, snapshot.Record); err != nil {
		t.Fatal(err)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.23.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatal("domain backup invalid", err)
	}
	cfg := a.Config()
	cfg.SchemaVersion = 12
	files["config.json"], _ = json.Marshal(cfg)
	bad, _ := backup.Pack(files, "v0.22.0")
	if _, err := a.ValidateBackup(bad); err == nil {
		t.Fatal("domain record missing schema protection")
	}
	if err := a.RestoreBackup(context.Background(), packed); err != nil {
		t.Fatal(err)
	}
	a.Apps.Client.BaseURL = upstream.URL
	ds, _ = a.Apps.CachedPagesDomains("legacy", name)
	if !ds.CacheMiss || ds.Record.PagesDomainIntent == nil || writes != count {
		t.Fatal("backup lost protection or replayed domain mutation")
	}
	// A same-name project replacement must not reconcile or accept the old intent.
	projectID = "replacement"
	if err := a.Apps.AcknowledgePagesDomain(context.Background(), "legacy", name, ds.Record.Revision); !errors.Is(err, apps.ErrPagesDrift) {
		t.Fatal("replacement project accepted", err)
	}
	projectID = "project-1"
	if task := request(base+"/domains/acknowledge", map[string]any{"confirmName": name, "revision": ds.Record.Revision}); task.State != "succeeded" || writes != count {
		t.Fatal("acknowledge replayed mutation", task)
	}
	// App-only override does not require Zone/DNS permissions and never alters global Token.
	effectiveToken = "fixture-app-token"
	if err := a.Apps.Configure(context.Background(), "legacy", accountID, effectiveToken, "pages", 0, false); err != nil {
		t.Fatal(err)
	}
	ds, err = a.Apps.RefreshPagesDomains(context.Background(), "legacy", name)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range ds.Items {
		if item.Name == "new.example.com" {
			current = item
		}
	}
	input = body(current.Name)
	input["fingerprint"] = current.Fingerprint
	domains[current.Name]["domain_id"] = "externally-replaced"
	count = writes
	if task := request(base+"/domains/detach", input); task.State != "failed" || writes != count {
		t.Fatal("stale hostname identity deleted")
	}
	ds, err = a.Apps.RefreshPagesDomains(context.Background(), "legacy", name)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range ds.Items {
		if item.Name == current.Name {
			current = item
		}
	}
	input = body(current.Name)
	input["fingerprint"] = current.Fingerprint
	mode = "lost-detach"
	if task := request(base+"/domains/detach", input); task.State != "succeeded" {
		t.Fatal("complete read-only absence failed to reconcile delete", task)
	}
	if domains["old.example.com"] == nil || domains["later.example.com"] == nil {
		t.Fatal("unrelated domains removed")
	}
	mode = "normal"
	snapshot = refresh()
	if _, err := a.Apps.AdoptPages(context.Background(), "legacy", name, snapshot.Project.Fingerprint, true, snapshot.Record.Revision); err != nil {
		t.Fatal(err)
	}
	snapshot = refresh()
	if snapshot.Record.Schema != 9 {
		t.Fatal("readoption downgraded record schema")
	}
	for _, path := range []string{base, base + "/domains", "/api/tasks"} {
		response := call(s, "GET", path, "", cookie, "", "")
		if response.Code != 200 || strings.Contains(response.Body.String(), "must-not-leak") || strings.Contains(response.Body.String(), effectiveToken) {
			t.Fatal("response leaked token or upstream diagnostic", path, response.Code)
		}
	}
}
