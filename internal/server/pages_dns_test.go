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
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestPagesDNSLifecycleTokensDriftAndRecovery(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	accountID, zoneID, recordID := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)
	name, hostname, projectID := "fixture", "site.example.com", "project-1"
	base := "/api/apps/accounts/legacy/pages/" + name + "/domains/dns/"
	remote := "/accounts/" + accountID + "/pages/projects"
	mode, writes, dnsReads, driftAt := "normal", 0, 0, 0
	var mu sync.Mutex
	records := map[string]map[string]any{}
	project := func() map[string]any {
		return map[string]any{"id": projectID, "name": name, "subdomain": "fixture-unique.pages.dev", "production_branch": "main", "source": map[string]string{"type": "direct_upload"}, "uses_functions": false, "domains": []string{"fixture-unique.pages.dev", hostname}, "deployment_configs": map[string]any{"production": map[string]any{}, "preview": map[string]any{}}}
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		isDNS := strings.HasPrefix(r.URL.Path, "/zones") || r.URL.Path == "/user/tokens/verify"
		expected := "fixture-pages-token"
		if isDNS {
			expected = "fixture-dns-token"
		}
		if r.Header.Get("Authorization") != "Bearer "+expected {
			t.Errorf("incorrect service token for %s", r.URL.Path)
		}
		var result any
		var info any
		switch {
		case r.URL.Path == "/user/tokens/verify":
			result = map[string]string{"status": "active"}
		case r.URL.Path == "/zones":
			result = []any{map[string]any{"id": zoneID, "name": "example.com", "status": "active", "paused": false, "account": map[string]string{"id": accountID}}}
			info = map[string]int{"page": 1, "per_page": 20, "total_pages": 1, "total_count": 1}
		case r.URL.Path == remote:
			result = []any{project()}
		case r.URL.Path == remote+"/"+name:
			result = project()
		case r.URL.Path == remote+"/"+name+"/domains":
			result = []any{map[string]any{"id": "binding-1", "domain_id": "domain-1", "name": hostname, "status": "pending", "created_on": "2026-01-01T00:00:00Z"}}
		case r.URL.Path == "/zones/"+zoneID+"/dns_records" && r.Method == "GET":
			dnsReads++
			if driftAt > 0 && dnsReads == driftAt {
				projectID = "replacement"
			}
			if mode == "unreadable" {
				w.WriteHeader(503)
				return
			}
			items := []any{}
			for _, record := range records {
				if search := r.URL.Query().Get("name"); search == "" || search == record["name"] {
					items = append(items, record)
				}
			}
			result = items
			info = map[string]int{"page": 1, "per_page": 50, "total_pages": 1, "total_count": len(items)}
		case r.URL.Path == "/zones/"+zoneID+"/dns_records" && r.Method == "POST":
			writes++
			var pending struct {
				Items []cloudflared.DNSPendingWrite `json:"items"`
			}
			err := a.Store.ReadJSON(a.Accounts.Account("legacy").Root+"/dns-write-intents.json", &pending)
			if err != nil || len(pending.Items) != 1 {
				t.Errorf("DNS write lacks durable intent: %v %v", pending, err)
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["name"] != hostname || body["content"] != "fixture-unique.pages.dev" || body["type"] != "CNAME" || body["ttl"] != float64(1) || len(body) != 5 {
				t.Errorf("unexpected Pages DNS payload: %v", body)
			}
			if mode == "reject" {
				w.WriteHeader(403)
				_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "errors": []any{map[string]string{"message": "must-not-leak"}}})
				return
			}
			body["id"] = recordID
			records[recordID], result = body, body
			if mode == "lost" {
				w.WriteHeader(500)
				return
			}
			if mode == "accepted-unreadable" {
				mode = "unreadable"
			}
		case strings.HasPrefix(r.URL.Path, "/zones/"+zoneID+"/dns_records/"):
			id := strings.TrimPrefix(r.URL.Path, "/zones/"+zoneID+"/dns_records/")
			if mode == "unreadable" {
				w.WriteHeader(503)
				return
			}
			if records[id] == nil {
				w.WriteHeader(404)
				_ = json.NewEncoder(w).Encode(map[string]bool{"success": false})
				return
			}
			if r.Method == "DELETE" {
				writes++
				delete(records, id)
				result = map[string]any{}
			} else {
				result = records[id]
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result, "result_info": info})
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	a.Accounts.Account("legacy").DNSAPIBase = upstream.URL
	if err := a.Apps.Configure(context.Background(), "legacy", accountID, "fixture-pages-token", "pages", 0, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.Accounts.Account("legacy").SetDNSToken(context.Background(), accountID, "fixture-dns-token", 0, true); err != nil {
		t.Fatal(err)
	}
	snapshot, err := a.Apps.RefreshPages(context.Background(), "legacy", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Apps.AdoptPages(context.Background(), "legacy", name, snapshot.Project.Fingerprint, false, 0); err != nil {
		t.Fatal(err)
	}
	request := func(action string, body any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, "POST", base+action, string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("%s: %d %s", action, response.Code, response.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(response.Body.Bytes(), &task)
		return waitForTask(t, a.Tasks, task.ID)
	}
	preview := func() apps.PagesDNSPreview {
		t.Helper()
		task := request("preview", apps.PagesDNSRequest{Hostname: hostname})
		if task.State != "succeeded" {
			t.Fatal("preview failed", task)
		}
		data, _ := json.Marshal(task.Result["preview"])
		var value apps.PagesDNSPreview
		_ = json.Unmarshal(data, &value)
		return value
	}
	body := func(value apps.PagesDNSPreview) apps.PagesDNSRequest {
		return apps.PagesDNSRequest{Hostname: hostname, ZoneID: zoneID, ConfirmHostname: hostname, Revision: value.Revision, Fingerprint: value.Fingerprint, Proxied: true}
	}
	for _, security := range []struct {
		cookie *http.Cookie
		csrf   string
		status int
	}{{nil, "", 401}, {cookie, "", 403}} {
		data, _ := json.Marshal(map[string]string{"hostname": hostname})
		response := call(s, "POST", base+"preview", string(data), security.cookie, security.csrf, "http://panel.test")
		if response.Code != security.status {
			t.Fatal("DNS endpoint lacks session/CSRF protection", response.Code)
		}
	}
	p := preview()
	if !p.CreateAllowed || p.Target != "fixture-unique.pages.dev" || p.DNS.Zone.ID != zoneID {
		t.Fatal("invalid derived preview", p)
	}
	input := body(p)
	input.ConfirmHostname = ""
	data, _ := json.Marshal(input)
	if response := call(s, "POST", base+"create", string(data), cookie, csrf, "http://panel.test"); response.Code != 400 {
		t.Fatal("unconfirmed DNS write accepted")
	}
	input = body(p)
	mode = "reject"
	if task := request("create", input); task.State != "failed" || strings.Contains(task.Error, "must-not-leak") || writes != 1 {
		t.Fatal("rejection mishandled", task)
	}
	mode, dnsReads, driftAt = "normal", 0, 3
	if task := request("create", input); task.State != "failed" || writes != 1 {
		t.Fatal("last identity guard allowed drift", task)
	}
	projectID, driftAt = "project-1", 0
	if task := request("create", body(preview())); task.State != "succeeded" || task.Result["verified"] != true || writes != 2 {
		t.Fatal("create failed", task)
	}
	p = preview()
	if p.CreateAllowed || len(p.Deletable) != 1 || len(p.DNS.Records) != 1 {
		t.Fatal("existing CNAME not handled", p)
	}
	input = body(p)
	input.RecordID = recordID
	records[recordID]["ttl"] = float64(300)
	if task := request("delete", input); task.State != "failed" || writes != 2 {
		t.Fatal("old fingerprint deleted changed record", task)
	}
	input = body(preview())
	input.RecordID = recordID
	if task := request("delete", input); task.State != "succeeded" || writes != 3 || records[recordID] != nil {
		t.Fatal("delete failed", task)
	}
	records[recordID] = map[string]any{"id": recordID, "type": "CNAME", "name": hostname, "content": "another.pages.dev", "ttl": 1, "proxied": true}
	p = preview()
	input = body(p)
	input.RecordID = recordID
	if p.CreateAllowed || len(p.Deletable) != 0 {
		t.Fatal("unrelated CNAME deletable", p)
	}
	if task := request("delete", input); task.State != "failed" || writes != 3 {
		t.Fatal("unrelated CNAME deleted", task)
	}
	delete(records, recordID)
	mode = "accepted-unreadable"
	if task := request("create", body(preview())); task.State != "partial" || task.Result["needsReview"] != true || writes != 4 || task.Result["name"] != name {
		t.Fatal("unknown accepted write lost protection", task)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.32.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatal("pending DNS backup invalid", err)
	}
	if err := a.RestoreBackup(context.Background(), packed); !errors.Is(err, cloudflared.ErrDNSWriteReviewRequired) {
		t.Fatal("restore bypassed pending DNS guard", err)
	}
	mode = "normal"
	p = preview()
	input = apps.PagesDNSRequest{Hostname: hostname, ZoneID: zoneID, IntentID: p.DNS.Pending[0].ID}
	if task := request("verify", input); task.State != "succeeded" || task.Result["verified"] != true {
		t.Fatal("pre-restore verification failed", task)
	}
	if err := a.RestoreBackup(context.Background(), packed); err != nil {
		t.Fatal(err)
	}
	a.Apps.Client.BaseURL = upstream.URL
	a.Accounts.Account("legacy").DNSAPIBase = upstream.URL
	mode = "normal"
	p = preview()
	if len(p.DNS.Pending) != 1 || p.CreateAllowed || len(p.Deletable) != 0 || writes != 4 {
		t.Fatalf("restored pending protection lost: preview=%+v writes=%d", p, writes)
	}
	input = apps.PagesDNSRequest{Hostname: hostname, ZoneID: zoneID, IntentID: p.DNS.Pending[0].ID}
	if task := request("verify", input); task.State != "succeeded" || task.Result["verified"] != true || writes != 4 {
		t.Fatal("read-only verification failed", task)
	}
	p = preview()
	input = body(p)
	input.RecordID = recordID
	if task := request("delete", input); task.State != "succeeded" {
		t.Fatal(task)
	}
	mode = "lost"
	if task := request("create", body(preview())); task.State != "partial" || task.Result["needsReview"] != true {
		t.Fatal("lost response auto-confirmed", task)
	}
	mode = "normal"
	p = preview()
	count := writes
	input = apps.PagesDNSRequest{Hostname: hostname, ZoneID: zoneID, IntentID: p.DNS.Pending[0].ID}
	if task := request("verify", input); task.State != "succeeded" || task.Result["verified"] != false || writes != count {
		t.Fatal("no-ID intent falsely confirmed", task)
	}
	input.ConfirmHostname = hostname
	if task := request("dismiss", input); task.State != "succeeded" || writes != count || records[recordID] == nil {
		t.Fatal("dismiss wrote DNS", task)
	}
	global, err := cloudflareapi.ReadGlobalToken(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Apps.ConfigureToken(context.Background(), "legacy", accountID, "", "pages", global.Revision, []string{"pages"}, false, true); err != nil {
		t.Fatal(err)
	}
	dnsAccount := a.Accounts.Account("legacy")
	status := dnsAccount.DNSTokenStatus()
	if _, _, err := dnsAccount.SetDNSToken(context.Background(), accountID, "", status.LocalRevision, false); err != nil {
		t.Fatal(err)
	}
	if task := request("preview", apps.PagesDNSRequest{Hostname: hostname}); task.State != "failed" || !strings.Contains(task.Error, cloudflared.ErrDNSNotConfigured.Error()) || writes != count {
		t.Fatal("Pages token bypassed DNS scope", task)
	}
	for _, path := range []string{"/api/tasks", "/api/apps/accounts/legacy/pages/" + name} {
		response := call(s, "GET", path, "", cookie, "", "")
		if response.Code != 200 || strings.Contains(response.Body.String(), "fixture-pages-token") || strings.Contains(response.Body.String(), "fixture-dns-token") || strings.Contains(response.Body.String(), "must-not-leak") {
			t.Fatal("response leaked credentials", path)
		}
	}
}
