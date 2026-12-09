package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerDomainsLifecycleAndUncertainWrites(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	ctx := context.Background()
	accountID, zoneID := strings.Repeat("a", 32), strings.Repeat("b", 32)
	otherID, originalID, newID := strings.Repeat("c", 32), strings.Repeat("d", 32), strings.Repeat("e", 32)
	enabled, previews := true, false
	domain := func(id, hostname, worker string) cloudflareapi.WorkerDomain {
		return cloudflareapi.WorkerDomain{ID: id, Hostname: hostname, Service: worker, Environment: "production", ZoneID: zoneID, ZoneName: "example.com", Enabled: &enabled, PreviewsEnabled: &previews}
	}
	domains := []cloudflareapi.WorkerDomain{domain(otherID, "occupied.example.com", "other-worker"), domain(originalID, "old.example.com", "fixture-worker")}
	mode, expectedToken := "", "global-fixture"
	mutations := 0
	upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+expectedToken {
			t.Error("domain operation did not use the effective application token")
			w.WriteHeader(403)
			return
		}
		send := func(value any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": value}) }
		prefix := "/accounts/" + accountID + "/workers"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == prefix+"/scripts":
			send([]map[string]any{{"id": "fixture-worker", "etag": "fixture"}})
		case r.Method == http.MethodGet && r.URL.Path == prefix+"/scripts/fixture-worker/settings":
			send(map[string]any{"compatibility_date": "2026-12-01", "bindings": []any{}})
		case r.Method == http.MethodGet && r.URL.Path == prefix+"/domains":
			if mode == "list-denied" || mode == "pending" {
				w.WriteHeader(403)
				return
			}
			send(domains)
		case r.Method == http.MethodGet && (r.URL.Path == "/zones" || r.URL.Path == "/zones/"+zoneID):
			account := accountID
			if mode == "foreign-zone" {
				account = strings.Repeat("f", 32)
			}
			zone := map[string]any{"id": zoneID, "name": "example.com", "status": "active", "paused": false, "account": map[string]string{"id": account}}
			if r.URL.Path == "/zones" {
				if r.URL.Query().Get("account.id") != accountID {
					t.Error("zone list not scoped to account")
				}
				send([]any{zone})
			} else {
				send(zone)
			}
		case r.Method == http.MethodGet && r.URL.Path == "/zones/"+zoneID+"/dns_records":
			if r.URL.Query().Get("name") == "dns.example.com" {
				send([]map[string]string{{"type": "CNAME", "name": "dns.example.com"}})
			} else {
				send([]any{})
			}
		case r.Method == http.MethodPut && r.URL.Path == prefix+"/scripts/fixture-worker/domains/records":
			mutations++
			var body struct {
				Scope   bool `json:"override_scope"`
				Origin  bool `json:"override_existing_origin"`
				DNS     bool `json:"override_existing_dns_record"`
				Origins []struct {
					Hostname string `json:"hostname"`
					Zone     string `json:"zone_id"`
					Enabled  bool   `json:"enabled"`
					Previews bool   `json:"previews_enabled"`
				} `json:"origins"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			if body.Scope || body.Origin || body.DNS || len(body.Origins) != 1 || body.Origins[0].Zone != zoneID || !body.Origins[0].Enabled || body.Origins[0].Previews {
				t.Error("binding may replace existing domains/DNS or enable previews")
				w.WriteHeader(400)
				return
			}
			if mode == "reject" {
				w.WriteHeader(403)
				return
			}
			if mode == "unknown" {
				mode = "pending"
				w.WriteHeader(503)
				return
			}
			domains = append(domains, domain(newID, body.Origins[0].Hostname, "fixture-worker"))
			if mode == "lost-response" {
				w.WriteHeader(503)
				return
			}
			send(nil)
		case r.Method == http.MethodDelete && r.URL.Path == prefix+"/domains/"+newID:
			mutations++
			filtered := []cloudflareapi.WorkerDomain{}
			for _, item := range domains {
				if item.ID != newID {
					filtered = append(filtered, item)
				}
			}
			domains = filtered
			if mode == "lost-response" {
				w.WriteHeader(503)
				return
			}
			send(nil)
		default:
			t.Errorf("unexpected Cloudflare request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(ctx, "legacy", accountID, expectedToken, "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	expectedToken = "application-override"
	if err := a.Apps.Configure(ctx, "legacy", accountID, expectedToken, "workers", 0, false); err != nil {
		t.Fatal(err)
	}
	read, err := a.Apps.RefreshWorker(ctx, "legacy", "fixture-worker")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Apps.AdoptWorker(ctx, "legacy", "fixture-worker", read.Worker.Fingerprint); err != nil {
		t.Fatal(err)
	}
	base := "/api/apps/accounts/legacy/workers/fixture-worker/domains"
	requestTask := func(path string, body any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, http.MethodPost, path, string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("request %s: %d %s", path, response.Code, response.Body)
		}
		var task tasks.Task
		if err := json.Unmarshal(response.Body.Bytes(), &task); err != nil {
			t.Fatal(err)
		}
		return waitForTask(t, a.Tasks, task.ID)
	}
	request := func(hostname string) apps.WorkerDomainRequest {
		t.Helper()
		snapshot, err := a.Apps.CachedWorker("legacy", "fixture-worker")
		if err != nil {
			t.Fatal(err)
		}
		return apps.WorkerDomainRequest{ConfirmName: "fixture-worker", Revision: snapshot.Record.Revision, Hostname: hostname, ZoneID: zoneID}
	}
	if task := requestTask("/api/apps/accounts/legacy/worker-zones/refresh", map[string]bool{"automatic": true}); task.State != "succeeded" {
		t.Fatalf("zone discovery: %+v", task)
	}
	zones, err := a.Apps.CachedWorkerZones("legacy")
	if err != nil || len(zones.Items) != 1 {
		t.Fatalf("zone cache: %+v %v", zones, err)
	}
	if task := requestTask(base+"/refresh", map[string]bool{"automatic": true}); task.State != "succeeded" {
		t.Fatalf("domain discovery: %+v", task)
	}
	snapshot, err := a.Apps.CachedWorkerDomains("legacy", "fixture-worker")
	if err != nil || len(snapshot.Items) != 1 || snapshot.Items[0].ID != originalID {
		t.Fatalf("domains crossed worker boundary: %+v %v", snapshot, err)
	}
	for _, hostname := range []string{"occupied.example.com", "dns.example.com", "outside.test"} {
		if task := requestTask(base+"/attach", request(hostname)); task.State != "failed" {
			t.Fatalf("conflicting domain accepted: %+v", task)
		}
	}
	mode = "foreign-zone"
	if task := requestTask(base+"/attach", request("new.example.com")); task.State != "failed" {
		t.Fatalf("foreign zone accepted: %+v", task)
	}
	if mutations != 0 {
		t.Fatal("preflight conflicts mutated remote resources")
	}
	mode = "lost-response"
	attached := requestTask(base+"/attach", request("new.example.com"))
	if attached.State != "succeeded" || attached.Result["verified"] != true || mutations != 1 {
		t.Fatalf("lost response was not reconciled: %+v", attached)
	}
	if a.Config().SchemaVersion != 5 {
		t.Fatal("domain state not protected from older binaries")
	}
	snapshot, err = a.Apps.CachedWorkerDomains("legacy", "fixture-worker")
	if err != nil || len(snapshot.Items) != 2 || snapshot.Record.DomainIntent != nil {
		t.Fatalf("attached domain/cache: %+v %v", snapshot, err)
	}
	// A subsequent domain change must retain the newer code-update record format.
	snapshot.Record.Schema = 3
	snapshot.Record.Update = &apps.WorkerUpdateState{
		Before:     apps.WorkerVersionSnapshot{VersionID: "previous-version", DeploymentID: "previous-deployment", SourceSHA256: strings.Repeat("1", 64), SettingsSHA256: strings.Repeat("2", 64)},
		ModuleName: "index.js", SourceSHA256: strings.Repeat("3", 64), SettingsSHA256: strings.Repeat("4", 64), ResolvedBy: "acknowledged", StartedAt: snapshot.Record.CreatedAt,
	}
	if err := a.Store.WriteJSON(apps.RecordPath("legacy", "workers", "fixture-worker"), snapshot.Record); err != nil {
		t.Fatal(err)
	}
	var added cloudflareapi.WorkerDomain
	for _, item := range snapshot.Items {
		if item.ID == newID {
			added = item
		}
	}
	detach := request(added.Hostname)
	detach.DomainID, detach.Fingerprint = added.ID, strings.Repeat("0", 64)
	if task := requestTask(base+"/detach", detach); task.State != "failed" || mutations != 1 {
		t.Fatalf("stale domain fingerprint accepted: %+v", task)
	}
	detach.Fingerprint = added.Fingerprint
	if task := requestTask(base+"/detach", detach); task.State != "succeeded" || task.Result["certificateRetained"] != true {
		t.Fatalf("detach result: %+v", task)
	}
	updated, err := a.Apps.CachedWorker("legacy", "fixture-worker")
	if err != nil || updated.Record.Schema != 3 || updated.Record.Update == nil || a.Config().SchemaVersion != 6 {
		t.Fatalf("domain operation downgraded the update record: %+v %v", updated, err)
	}
	if len(domains) != 2 || domains[0].ID != otherID || domains[1].ID != originalID {
		t.Fatal("domain change removed unrelated binding")
	}
	mode = "unknown"
	uncertain := requestTask(base+"/attach", request("pending.example.com"))
	if uncertain.State != "partial" || uncertain.Result["verifyRequired"] != true {
		t.Fatalf("unknown outcome not retained: %+v", uncertain)
	}
	snapshot, err = a.Apps.CachedWorkerDomains("legacy", "fixture-worker")
	if err != nil || snapshot.Record.DomainIntent == nil || len(snapshot.Items) != 1 {
		t.Fatalf("pending state/cache lost: %+v %v", snapshot, err)
	}
	if err := a.Apps.ForgetWorker(ctx, "legacy", "fixture-worker", snapshot.Record.Revision); !errors.Is(err, apps.ErrDomainPending) {
		t.Fatalf("pending domain allowed releasing management: %v", err)
	}
	if task := requestTask(base+"/attach", request("pending.example.com")); task.State != "failed" || mutations != 3 {
		t.Fatalf("uncertain operation replayed: %+v", task)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.15.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RestoreBackup(ctx, packed); err != nil {
		t.Fatalf("pending domain backup restore: %v", err)
	}
	if task := requestTask(base+"/acknowledge", map[string]any{"confirmName": "fixture-worker", "revision": snapshot.Record.Revision}); task.State != "failed" {
		t.Fatalf("failed read acknowledged pending mutation: %+v", task)
	}
	mode = ""
	if task := requestTask(base+"/acknowledge", map[string]any{"confirmName": "fixture-worker", "revision": snapshot.Record.Revision}); task.State != "succeeded" || mutations != 3 {
		t.Fatalf("acknowledge replayed or failed: %+v", task)
	}
	snapshot, err = a.Apps.CachedWorkerDomains("legacy", "fixture-worker")
	if err != nil || snapshot.Record.DomainIntent != nil {
		t.Fatalf("acknowledgment not persisted: %+v %v", snapshot, err)
	}
	mode = "reject"
	if task := requestTask(base+"/attach", request("rejected.example.com")); task.State != "failed" {
		t.Fatalf("explicit rejection: %+v", task)
	}
	snapshot, err = a.Apps.CachedWorkerDomains("legacy", "fixture-worker")
	if err != nil || snapshot.Record.DomainIntent != nil {
		t.Fatal("explicit rejection left pending state")
	}
}
