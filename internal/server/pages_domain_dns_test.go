package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/app"
	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type domainDNSFixture struct {
	t                          *testing.T
	a                          *app.App
	s                          *Server
	cookie                     *http.Cookie
	csrf, base, mode, upstream string
	domains, records           map[string]map[string]any
	writes                     []string
	drift                      bool
	projectID                  string
	attachZone                 string
	dnsForbidden               bool
	finalProjectDrift          bool
	dnsReadsAfterPages         int
}

func newDomainDNSFixture(t *testing.T) *domainDNSFixture {
	a, s, cookie, csrf := testServer(t)
	f := &domainDNSFixture{t: t, a: a, s: s, cookie: cookie, csrf: csrf, base: "/api/apps/accounts/legacy/pages/fixture/domains", domains: map[string]map[string]any{}, records: map[string]map[string]any{}}
	account, zone := strings.Repeat("a", 32), strings.Repeat("b", 32)
	remote := "/accounts/" + account + "/pages/projects"
	project := func() map[string]any {
		id := "project-1"
		if f.projectID != "" {
			id = f.projectID
		}
		return map[string]any{"id": id, "name": "fixture", "subdomain": "actual.pages.dev", "production_branch": "main", "uses_functions": false, "domains": []string{}, "deployment_configs": map[string]any{"production": map[string]any{}, "preview": map[string]any{}}}
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dns := strings.HasPrefix(r.URL.Path, "/zones") || r.URL.Path == "/user/tokens/verify"
		if dns && f.dnsForbidden {
			t.Error("acknowledge unexpectedly required DNS access", r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		expected := "pages-fixture-token"
		if dns {
			expected = "dns-fixture-token"
		}
		if r.Header.Get("Authorization") != "Bearer "+expected {
			t.Error("service token isolation violated", r.URL.Path)
		}
		var result, info any
		switch {
		case r.URL.Path == "/user/tokens/verify":
			result = map[string]string{"status": "active"}
		case r.URL.Path == "/zones":
			result = []any{map[string]any{"id": zone, "name": "example.com", "status": "active", "paused": false, "account": map[string]string{"id": account}}}
			info = map[string]int{"page": 1, "per_page": 20, "total_pages": 1, "total_count": 1}
		case r.URL.Path == remote:
			result = []any{project()}
		case r.URL.Path == remote+"/fixture":
			result = project()
		case strings.HasPrefix(r.URL.Path, remote+"/fixture/domains"):
			if r.Method == "GET" {
				result = []any{}
				for _, value := range f.domains {
					result = append(result.([]any), value)
				}
			} else {
				f.writes = append(f.writes, "pages:"+r.Method)
				data, err := a.Store.Read(apps.RecordPath("legacy", "pages", "fixture"), 64<<10)
				record, parseErr := apps.ParseRecord(apps.RecordPath("legacy", "pages", "fixture"), data)
				if err != nil || parseErr != nil || record.PagesDomainIntent == nil || record.PagesDomainIntent.DNS == nil || record.Schema != 16 || a.Config().SchemaVersion != 22 {
					t.Error("combination intent not durable before Pages", err, parseErr, record)
				}
				if f.mode == "pages-reject" {
					w.WriteHeader(403)
					_, _ = w.Write([]byte(`{"success":false}`))
					return
				}
				hostname := strings.TrimPrefix(r.URL.Path, remote+"/fixture/domains/")
				if r.Method == "POST" {
					var body map[string]string
					_ = json.NewDecoder(r.Body).Decode(&body)
					hostname = body["name"]
					f.domains[hostname] = map[string]any{"id": "binding-1", "domain_id": "domain-1", "name": hostname, "status": "pending", "created_on": "2026-01-01T00:00:00Z"}
					if f.attachZone != "" {
						f.domains[hostname]["zone_tag"] = f.attachZone
					}
					result = f.domains[hostname]
				} else {
					delete(f.domains, hostname)
					result = map[string]any{}
				}
				if f.drift {
					f.records[strings.Repeat("c", 32)] = map[string]any{"id": strings.Repeat("c", 32), "type": "TXT", "name": hostname, "content": "drift", "ttl": 1, "proxied": false}
				}
				if f.mode == "pages-lost" {
					w.WriteHeader(500)
					return
				}
			}
		case r.URL.Path == "/zones/"+zone+"/dns_records" && r.Method == "GET":
			if len(f.writes) == 1 {
				f.dnsReadsAfterPages++
				if f.finalProjectDrift && f.dnsReadsAfterPages == 3 {
					f.projectID = "replacement"
				}
			}
			if f.mode == "dns-unreadable" {
				w.WriteHeader(503)
				return
			}
			result = []any{}
			for _, value := range f.records {
				result = append(result.([]any), value)
			}
			info = map[string]int{"page": 1, "per_page": 50, "total_pages": 1, "total_count": len(f.records)}
		case strings.HasPrefix(r.URL.Path, "/zones/"+zone+"/dns_records"):
			recordID := strings.TrimPrefix(r.URL.Path, "/zones/"+zone+"/dns_records/")
			if r.Method != "GET" {
				f.writes = append(f.writes, "dns:"+r.Method)
				data, _ := a.Store.Read(apps.RecordPath("legacy", "pages", "fixture"), 64<<10)
				record, err := apps.ParseRecord(apps.RecordPath("legacy", "pages", "fixture"), data)
				if err != nil || record.PagesDomainIntent.DNS.Stage != "dns_submitted" {
					t.Error("DNS stage not durable before write", err)
				}
				if f.mode == "dns-reject" {
					w.WriteHeader(403)
					_, _ = w.Write([]byte(`{"success":false}`))
					return
				}
				if r.Method == "POST" {
					var body map[string]any
					_ = json.NewDecoder(r.Body).Decode(&body)
					recordID = strings.Repeat("c", 32)
					body["id"] = recordID
					if body["content"] != "actual.pages.dev" || len(f.domains) == 0 {
						t.Error("DNS created before Pages or wrong target", body)
					}
					f.records[recordID], result = body, body
				} else {
					delete(f.records, recordID)
					result = map[string]any{}
				}
				if f.mode == "dns-lost" {
					w.WriteHeader(500)
					return
				}
				if f.mode == "dns-accepted-unreadable" {
					f.mode = "dns-unreadable"
				}
			} else {
				if f.mode == "dns-unreadable" {
					w.WriteHeader(503)
					return
				}
				if f.records[recordID] == nil {
					w.WriteHeader(404)
					_, _ = w.Write([]byte(`{"success":false}`))
					return
				}
				result = f.records[recordID]
			}
		default:
			t.Error("unexpected cloud request", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result, "result_info": info})
	}))
	t.Cleanup(upstream.Close)
	f.upstream = upstream.URL
	a.Apps.Client.BaseURL, a.Accounts.Account("legacy").DNSAPIBase = upstream.URL, upstream.URL
	if err := a.Apps.Configure(context.Background(), "legacy", account, "pages-fixture-token", "pages", 0, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.Accounts.Account("legacy").SetDNSToken(context.Background(), account, "dns-fixture-token", 0, true); err != nil {
		t.Fatal(err)
	}
	p, err := a.Apps.RefreshPages(context.Background(), "legacy", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Apps.AdoptPages(context.Background(), "legacy", "fixture", p.Project.Fingerprint, false, 0); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *domainDNSFixture) request(action string, body any) tasks.Task {
	f.t.Helper()
	data, _ := json.Marshal(body)
	response := call(f.s, "POST", f.base+"/"+action, string(data), f.cookie, f.csrf, "http://panel.test")
	if response.Code != 202 {
		f.t.Fatalf("%s: %d %s", action, response.Code, response.Body)
	}
	var task tasks.Task
	_ = json.Unmarshal(response.Body.Bytes(), &task)
	return waitForTask(f.t, f.a.Tasks, task.ID)
}

func (f *domainDNSFixture) preview(action string) apps.PagesDomainDNSPreview {
	f.t.Helper()
	task := f.request("lifecycle/preview", map[string]string{"action": action, "hostname": "site.example.com"})
	if task.State != "succeeded" {
		f.t.Fatal("preview", task)
	}
	data, _ := json.Marshal(task.Result["preview"])
	var p apps.PagesDomainDNSPreview
	_ = json.Unmarshal(data, &p)
	return p
}

func (f *domainDNSFixture) change(action, operation string) tasks.Task {
	p := f.preview(action)
	return f.changePreview(action, operation, p)
}

func (f *domainDNSFixture) changePreview(action, operation string, p apps.PagesDomainDNSPreview) tasks.Task {
	return f.request(action, apps.PagesDomainRequest{ConfirmName: "fixture", ConfirmHostname: p.Hostname, Hostname: p.Hostname, Revision: p.Revision, ProjectFingerprint: p.ProjectFingerprint, Fingerprint: p.DomainFingerprint, DNS: &apps.PagesDomainDNSRequest{Operation: operation, ZoneID: p.DNS.Zone.ID, RecordID: func() string {
		if operation == "delete" {
			return p.Deletable[0]
		}
		return ""
	}(), Fingerprint: p.Fingerprint, Proxied: true}})
}

func TestPagesDomainDNSPreflightConflictAndDetachRejection(t *testing.T) {
	f := newDomainDNSFixture(t)
	p := f.preview("attach")
	f.records[strings.Repeat("c", 32)] = map[string]any{"id": strings.Repeat("c", 32), "type": "TXT", "name": "site.example.com", "content": "unrelated", "ttl": 1, "proxied": false}
	if task := f.changePreview("attach", "create", p); task.State != "failed" || len(f.writes) != 0 {
		t.Fatal("changed DNS allowed Pages write", task)
	}
	p = f.preview("attach")
	if p.CreateAllowed || p.KeepAllowed || len(p.Deletable) != 0 {
		t.Fatal("conflict is writable", p)
	}
	if task := f.changePreview("attach", "create", p); task.State != "failed" || len(f.writes) != 0 {
		t.Fatal("conflict allowed Pages write", task)
	}
	delete(f.records, strings.Repeat("c", 32))
	if task := f.change("attach", "create"); task.State != "succeeded" {
		t.Fatal(task)
	}
	f.mode = "pages-reject"
	if task := f.change("detach", "delete"); task.State != "failed" || len(f.writes) != 3 || len(f.domains) != 1 || len(f.records) != 1 {
		t.Fatal("Pages detach failure removed DNS", task, f.writes)
	}
}

func TestPagesDomainDNSPendingGuardsAndFormatProtection(t *testing.T) {
	f := newDomainDNSFixture(t)
	f.mode = "dns-reject"
	if task := f.change("attach", "create"); task.State != "partial" {
		t.Fatal(task)
	}
	p := f.preview("continue")
	f.projectID = "replacement"
	if task := f.request("lifecycle/continue", map[string]any{"hostname": p.Hostname, "confirmHostname": p.Hostname, "revision": p.Revision, "fingerprint": p.Fingerprint}); task.State != "failed" || len(f.writes) != 2 {
		t.Fatal("replacement project accepted", task)
	}
	f.projectID = ""
	file := apps.RecordPath("legacy", "pages", "fixture")
	data, _ := f.a.Store.Read(file, 64<<10)
	record, err := apps.ParseRecord(file, data)
	if err != nil {
		t.Fatal(err)
	}
	record.Schema = 15
	lowered, _ := json.Marshal(record)
	if _, err := apps.ParseRecord(file, lowered); err == nil {
		t.Fatal("old record schema accepted lifecycle")
	}
	record.Schema = 16
	record.PagesDomainIntent.DNS.Stage = "dns_submitted"
	record.PagesDomainIntent.DNS.TaskID = strings.Repeat("1", 24)
	if err := f.a.Store.WriteJSON(file, record); err != nil {
		t.Fatal(err)
	}
	if task := f.request("lifecycle/continue", map[string]any{"hostname": p.Hostname, "confirmHostname": p.Hostname, "revision": p.Revision, "fingerprint": p.Fingerprint}); task.State != "failed" || len(f.writes) != 2 {
		t.Fatal("submitted stage replayed", task)
	}
	if task := f.request("lifecycle/verify", map[string]any{"hostname": p.Hostname, "confirmHostname": p.Hostname, "revision": p.Revision}); task.State != "partial" || len(f.writes) != 2 {
		t.Fatal("missing journal claimed success", task)
	}
	files, err := backup.Collect(f.a.Store)
	if err != nil {
		t.Fatal(err)
	}
	var cfg config.Config
	_ = json.Unmarshal(files["config.json"], &cfg)
	cfg.SchemaVersion = 21
	files["config.json"], _ = json.Marshal(cfg)
	packed, err := backup.Pack(files, "v0.33.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.ValidateBackup(packed); err == nil {
		t.Fatal("lower config schema accepted lifecycle")
	}
}

func TestPagesDomainDNSFinalIdentityGuard(t *testing.T) {
	f := newDomainDNSFixture(t)
	f.finalProjectDrift = true
	if task := f.change("attach", "create"); task.State != "partial" || len(f.writes) != 1 || len(f.records) != 0 {
		t.Fatal("final Pages identity drift allowed DNS mutation", task, f.writes)
	}
	f.projectID = ""
	ds, err := f.a.Apps.RefreshPagesDomains(context.Background(), "legacy", "fixture")
	if err != nil || ds.Record.PagesDomainIntent == nil || ds.Record.PagesDomainIntent.DNS.Stage != "dns_ready" {
		t.Fatal("known guard refusal not recoverable", ds, err)
	}
}

func TestPagesDomainDNSZoneGuard(t *testing.T) {
	f := newDomainDNSFixture(t)
	f.attachZone = strings.Repeat("d", 32)
	if task := f.change("attach", "create"); task.State != "partial" || len(f.writes) != 1 || len(f.records) != 0 {
		t.Fatal("different Pages zone allowed DNS mutation", task, f.writes)
	}
}

func TestPagesDomainDNSAcknowledgeWithoutDNSAccess(t *testing.T) {
	f := newDomainDNSFixture(t)
	f.mode = "dns-lost"
	if task := f.change("attach", "create"); task.State != "partial" {
		t.Fatal(task)
	}
	ds, err := f.a.Apps.CachedPagesDomains("legacy", "fixture")
	if err != nil || ds.Record == nil || ds.Record.PagesDomainIntent == nil || ds.Record.PagesDomainIntent.DNS.Stage != "dns_submitted" {
		t.Fatal("missing submitted lifecycle", ds, err)
	}
	zoneID := ds.Record.PagesDomainIntent.DNS.ZoneID
	f.dnsForbidden = true
	if task := f.request("acknowledge", map[string]any{"confirmName": "fixture", "revision": ds.Record.Revision}); task.State != "succeeded" {
		t.Fatal("acknowledge required unavailable DNS access", task)
	}
	pending, err := f.a.Accounts.PendingDNSWrites("legacy", zoneID)
	if err != nil || len(pending) != 0 {
		t.Fatal("DNS journal not dismissed locally", pending, err)
	}
	ds, err = f.a.Apps.CachedPagesDomains("legacy", "fixture")
	if err != nil || ds.Record.PagesDomainIntent != nil || len(f.writes) != 2 || len(f.domains) != 1 || len(f.records) != 1 {
		t.Fatal("acknowledge changed remote resources", ds, err, f.writes)
	}
}

func TestPagesDomainDNSCombinationSuccessAndKeep(t *testing.T) {
	f := newDomainDNSFixture(t)
	if task := f.change("attach", "create"); task.State != "succeeded" || task.Result["dnsChanged"] != true || strings.Join(f.writes, ",") != "pages:POST,dns:POST" {
		t.Fatal("attach combination", task, f.writes)
	}
	if ds, err := f.a.Apps.CachedPagesDomains("legacy", "fixture"); err != nil || ds.CacheMiss || len(ds.Items) != 1 {
		t.Fatal("completed combination did not refresh domains", ds, err)
	}
	if task := f.change("detach", "delete"); task.State != "succeeded" || len(f.domains)+len(f.records) != 0 || strings.Join(f.writes, ",") != "pages:POST,dns:POST,pages:DELETE,dns:DELETE" {
		t.Fatal("detach combination", task, f.writes)
	}
	f.records[strings.Repeat("c", 32)] = map[string]any{"id": strings.Repeat("c", 32), "type": "CNAME", "name": "site.example.com", "content": "actual.pages.dev", "ttl": 300, "proxied": false}
	if task := f.change("attach", "keep"); task.State != "succeeded" || task.Result["dnsChanged"] != false || len(f.writes) != 5 {
		t.Fatal("keep overwrote existing CNAME", task, f.writes)
	}
}

func TestPagesDomainDNSFailuresAndExplicitContinue(t *testing.T) {
	for _, mode := range []string{"pages-reject", "dns-reject", "drift", "pages-lost"} {
		t.Run(mode, func(t *testing.T) {
			f := newDomainDNSFixture(t)
			f.mode, f.drift = mode, mode == "drift"
			task := f.change("attach", "create")
			want := "partial"
			if mode == "pages-reject" {
				want = "failed"
			}
			if task.State != want {
				t.Fatal("incorrect terminal state", task)
			}
			writes := len(f.writes)
			f.mode, f.drift = "", false
			ds, err := f.a.Apps.RefreshPagesDomains(context.Background(), "legacy", "fixture")
			if err != nil || len(f.writes) != writes {
				t.Fatal("refresh replayed remote write", err, f.writes)
			}
			if mode == "pages-reject" {
				if ds.Record.PagesDomainIntent != nil || len(f.records) != 0 {
					t.Fatal("rejected Pages changed DNS")
				}
				return
			}
			if ds.Record.PagesDomainIntent == nil {
				t.Fatal("partial operation lost lifecycle")
			}
			if mode == "pages-lost" {
				if task := f.request("lifecycle/continue", map[string]any{"hostname": "site.example.com", "confirmHostname": "site.example.com", "revision": ds.Record.Revision, "fingerprint": strings.Repeat("0", 64)}); task.State != "failed" || len(f.writes) != writes {
					t.Fatal("unknown Pages attach replayed", task)
				}
				return
			}
			if ds.Record.PagesDomainIntent.DNS.Stage != "dns_ready" {
				t.Fatal("DNS not ready after known pre-write failure", ds.Record.PagesDomainIntent)
			}
			delete(f.records, strings.Repeat("c", 32))
			p := f.preview("continue")
			if task := f.request("lifecycle/continue", map[string]any{"hostname": p.Hostname, "confirmHostname": p.Hostname, "revision": p.Revision, "fingerprint": p.Fingerprint}); task.State != "succeeded" || len(f.writes) != writes+1 {
				t.Fatal("explicit DNS continue", task, f.writes)
			}
		})
	}
}

func TestPagesDomainDNSUnknownZIPRecoveryAndAcknowledge(t *testing.T) {
	for _, mode := range []string{"dns-lost", "dns-accepted-unreadable"} {
		t.Run(mode, func(t *testing.T) {
			f := newDomainDNSFixture(t)
			f.mode = mode
			if task := f.change("attach", "create"); task.State != "partial" {
				t.Fatal("unknown DNS claimed success", task)
			}
			apiToken, err := f.a.Store.Read("cloudflare/api-token.json", 64<<10)
			if err != nil {
				t.Fatal("read fixture API token", err)
			}
			dnsToken, err := f.a.Store.Read(f.a.Accounts.Account("legacy").Root+"/dns-token.json", 64<<10)
			if err != nil {
				t.Fatal("read fixture DNS token", err)
			}
			files, err := backup.Collect(f.a.Store)
			if err != nil {
				t.Fatal(err)
			}
			packed, err := backup.Pack(files, "v0.33.0")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.a.ValidateBackup(packed); err != nil {
				t.Fatal("backup rejected lifecycle", err)
			}
			other, server, cookie, csrf := testServer(t)
			if err := other.RestoreBackup(context.Background(), packed); err != nil {
				t.Fatal("restore", err)
			}
			f.a, f.s, f.cookie, f.csrf = other, server, cookie, csrf
			f.a.Apps.Client.BaseURL, f.a.Accounts.Account("legacy").DNSAPIBase = f.upstream, f.upstream
			if err := f.a.Store.Write("cloudflare/api-token.json", apiToken); err != nil {
				t.Fatal("restore fixture API token", err)
			}
			if err := f.a.Store.Write(f.a.Accounts.Account("legacy").Root+"/dns-token.json", dnsToken); err != nil {
				t.Fatal("restore fixture DNS token", err)
			}
			f.mode = ""
			ds, err := f.a.Apps.RefreshPagesDomains(context.Background(), "legacy", "fixture")
			if err != nil || ds.Record.PagesDomainIntent == nil || ds.Record.PagesDomainIntent.DNS.Stage != "dns_submitted" || len(f.writes) != 2 {
				t.Fatal("ZIP/refresh lost uncertainty", err, ds)
			}
			task := f.request("lifecycle/verify", map[string]any{"hostname": "site.example.com", "confirmHostname": "site.example.com", "revision": ds.Record.Revision})
			if mode == "dns-accepted-unreadable" {
				if task.State != "succeeded" {
					t.Fatal("known ID not verified", task)
				}
			} else {
				if task.State != "partial" {
					t.Fatal("same-name unknown ID claimed", task)
				}
				ds, _ = f.a.Apps.CachedPagesDomains("legacy", "fixture")
				if task := f.request("acknowledge", map[string]any{"confirmName": "fixture", "revision": ds.Record.Revision}); task.State != "succeeded" {
					t.Fatal("abandon", task)
				}
			}
			ds, _ = f.a.Apps.CachedPagesDomains("legacy", "fixture")
			if ds.Record.PagesDomainIntent != nil || len(f.writes) != 2 {
				t.Fatal("recovery rewrote DNS", ds, f.writes)
			}
		})
	}
}
