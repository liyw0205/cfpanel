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
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestWorkerAccessLifecycleAndRecovery(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	ctx := context.Background()
	accountID, zoneID := strings.Repeat("a", 32), strings.Repeat("b", 32)
	otherID, excludedID, newID := strings.Repeat("c", 32), strings.Repeat("d", 32), strings.Repeat("e", 32)
	routes := []map[string]any{{"id": otherID, "pattern": "other.example.com/*", "script": "other-worker"}, {"id": excludedID, "pattern": "example.com/private/*", "script": nil}}
	dev := map[string]bool{"enabled": true, "previews_enabled": false}
	mode, expectedToken := "", "global-access-fixture"
	mutations, zoneReads := 0, 0
	recordPath := apps.RecordPath("legacy", "workers", "fixture-worker")
	upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+expectedToken {
			t.Error("wrong effective token")
			w.WriteHeader(403)
			return
		}
		send := func(value any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": value}) }
		prefix := "/accounts/" + accountID + "/workers"
		routePath := "/zones/" + zoneID + "/workers/routes"
		if r.Method != "GET" {
			mutations++
			data, err := a.Store.Read(recordPath, 64<<10)
			record, parseErr := apps.ParseRecord(recordPath, data)
			if err != nil || parseErr != nil || record.AccessIntent == nil || record.Schema != 6 || a.Config().SchemaVersion != 9 {
				t.Error("write not preceded by durable intent and schema upgrade")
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
		}
		switch {
		case r.Method == "GET" && r.URL.Path == prefix+"/scripts":
			send([]map[string]any{{"id": "fixture-worker", "etag": "fixture"}})
		case r.Method == "GET" && r.URL.Path == prefix+"/scripts/fixture-worker/settings":
			send(map[string]any{"compatibility_date": "2026-12-01", "bindings": []any{}})
		case r.Method == "GET" && r.URL.Path == prefix+"/subdomain":
			send(map[string]string{"subdomain": "test-account"})
		case r.URL.Path == prefix+"/scripts/fixture-worker/subdomain":
			if r.Method == "GET" {
				if mode == "pending" {
					w.WriteHeader(503)
					return
				}
				send(dev)
			} else if r.Method == "POST" {
				var body map[string]bool
				if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 {
					t.Error("wrong subdomain body")
				}
				dev = body
				if mode == "lost-response" {
					w.WriteHeader(503)
					return
				}
				send(dev)
			} else {
				t.Errorf("unexpected subdomain method %s", r.Method)
				w.WriteHeader(400)
			}
		case r.Method == "GET" && r.URL.Path == "/zones/"+zoneID:
			zoneReads++
			account := accountID
			if mode == "foreign-zone" {
				account = strings.Repeat("f", 32)
			}
			send(map[string]any{"id": zoneID, "name": "example.com", "status": "active", "paused": false, "account": map[string]string{"id": account}})
		case r.Method == "GET" && r.URL.Path == routePath:
			if mode == "pending" {
				w.WriteHeader(503)
				return
			}
			send(routes)
		case r.Method == "POST" && r.URL.Path == routePath:
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 || body["script"] != "fixture-worker" {
				t.Error("wrong route create body")
			}
			routes = append(routes, map[string]any{"id": newID, "pattern": body["pattern"], "script": body["script"]})
			if mode == "lost-response" {
				w.WriteHeader(503)
				return
			}
			send(routes[len(routes)-1])
		case r.Method == "PUT" && r.URL.Path == routePath+"/"+newID:
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 || body["script"] != "fixture-worker" {
				t.Error("wrong route update body")
			}
			routes[len(routes)-1]["pattern"] = body["pattern"]
			send(routes[len(routes)-1])
		case r.Method == "DELETE" && r.URL.Path == routePath+"/"+newID:
			routes = routes[:len(routes)-1]
			if mode == "lost-response" {
				w.WriteHeader(503)
				return
			}
			send(map[string]string{"id": newID})
		default:
			t.Errorf("unexpected upstream call %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(ctx, "legacy", accountID, expectedToken, "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	expectedToken = "access-override-fixture"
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
	base := "/api/apps/accounts/legacy/workers/fixture-worker/access/"
	submit := func(scope, action string, body any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, "POST", base+scope+"/"+action, string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("%s: %d %s", action, response.Code, response.Body)
		}
		var task tasks.Task
		if err := json.Unmarshal(response.Body.Bytes(), &task); err != nil {
			t.Fatal(err)
		}
		return waitForTask(t, a.Tasks, task.ID)
	}
	refresh := func(scope string) apps.WorkerAccessSnapshot {
		t.Helper()
		snapshot, err := a.Apps.RefreshWorkerAccess(ctx, "legacy", "fixture-worker", scope)
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	request := func(scope, routeID, pattern string) apps.WorkerAccessRequest {
		t.Helper()
		snapshot, err := a.Apps.CachedWorkerAccess("legacy", "fixture-worker", scope)
		if err != nil {
			t.Fatal(err)
		}
		fingerprint := snapshot.Fingerprint
		for _, route := range snapshot.Items {
			if route.ID == routeID {
				fingerprint = route.Fingerprint
			}
		}
		return apps.WorkerAccessRequest{ConfirmName: "fixture-worker", Revision: snapshot.Record.Revision, Fingerprint: fingerprint, RouteID: routeID, Pattern: pattern}
	}
	if response := call(s, "GET", base+zoneID, "", nil, "", ""); response.Code != 401 {
		t.Fatal("unauthenticated access")
	}
	if response := call(s, "POST", base+zoneID+"/refresh", `{}`, cookie, "", "http://panel.test"); response.Code != 403 {
		t.Fatal("missing csrf accepted")
	}
	if task := submit(zoneID, "refresh", map[string]bool{"automatic": true}); task.State != "succeeded" {
		t.Fatal(task)
	}
	if snapshot := refresh(zoneID); len(snapshot.Items) != 2 {
		t.Fatal("zone routes/exclusions missing")
	}
	for _, pattern := range []string{"other.example.com/*", "example.com/private/*", "outside.test/*"} {
		if task := submit(zoneID, "create", request(zoneID, "", pattern)); task.State != "failed" || mutations != 0 {
			t.Fatal("conflicting or foreign route accepted")
		}
	}
	mode = "foreign-zone"
	if task := submit(zoneID, "create", request(zoneID, "", "new.example.com/*")); task.State != "failed" || mutations != 0 {
		t.Fatal("cross-account zone accepted")
	}
	mode = "reject"
	if task := submit(zoneID, "create", request(zoneID, "", "new.example.com/*")); task.State != "failed" || mutations != 1 {
		t.Fatal("rejection not handled")
	}
	if snapshot, _ := a.Apps.CachedWorkerAccess("legacy", "fixture-worker", zoneID); snapshot.Record.AccessIntent != nil {
		t.Fatal("definite rejection remained pending")
	}
	mode = "lost-response"
	if task := submit(zoneID, "create", request(zoneID, "", "HTTPS://New.Example.COM/API/*")); task.State != "succeeded" || mutations != 2 {
		t.Fatalf("lost response not verified: %+v", task)
	}
	if routes[2]["pattern"] != "https://new.example.com/API/*" {
		t.Fatal("path case changed")
	}
	mode = ""
	for _, id := range []string{otherID, excludedID} {
		if task := submit(zoneID, "delete", request(zoneID, id, "")); task.State != "failed" || mutations != 2 {
			t.Fatal("foreign route modified")
		}
	}
	stale := request(zoneID, newID, "example.com/updated/*")
	routes[2]["pattern"] = "example.com/drift/*"
	if task := submit(zoneID, "update", stale); task.State != "failed" || mutations != 2 {
		t.Fatal("stale update applied")
	}
	refresh(zoneID)
	if task := submit(zoneID, "update", request(zoneID, newID, "example.com/updated/*")); task.State != "succeeded" || mutations != 3 {
		t.Fatalf("update failed: %+v", task)
	}
	mode = "unknown"
	if task := submit(zoneID, "delete", request(zoneID, newID, "")); task.State != "partial" || task.Result["verifyRequired"] != true || mutations != 4 {
		t.Fatal("uncertain delete not retained")
	}
	snapshot, err := a.Apps.CachedWorkerAccess("legacy", "fixture-worker", zoneID)
	if err != nil || snapshot.Record.AccessIntent == nil {
		t.Fatal("missing durable intent")
	}
	if err := a.Apps.ForgetWorker(ctx, "legacy", "fixture-worker", snapshot.Record.Revision); !errors.Is(err, apps.ErrAccessPending) {
		t.Fatal("pending record forgotten")
	}
	if _, err := a.Apps.ReadWorkerEditor(ctx, "legacy", "fixture-worker"); !errors.Is(err, apps.ErrAccessPending) {
		t.Fatal("pending access did not block editor")
	}
	for suffix, body := range map[string]any{
		"domains/attach": map[string]any{"confirmName": "fixture-worker", "revision": snapshot.Record.Revision, "hostname": "new.example.com", "zoneId": zoneID},
		"update":         map[string]any{"confirmName": "fixture-worker", "revision": snapshot.Record.Revision, "fingerprint": strings.Repeat("a", 64), "bindings": []any{map[string]string{"name": "MODE", "type": "plain_text", "action": "set", "value": "production"}}},
	} {
		data, _ := json.Marshal(body)
		response := call(s, "POST", "/api/apps/accounts/legacy/workers/fixture-worker/"+suffix, string(data), cookie, csrf, "http://panel.test")
		var task tasks.Task
		if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &task) != nil {
			t.Fatalf("pending mutation submission: %d", response.Code)
		}
		if done := waitForTask(t, a.Tasks, task.ID); done.State != "failed" || mutations != 4 {
			t.Fatal("pending access did not block another mutation")
		}
	}
	if _, err := a.Apps.AdoptWorker(ctx, "legacy", "fixture-worker", read.Worker.Fingerprint); !errors.Is(err, apps.ErrAccessPending) {
		t.Fatal("adopt bypassed pending state")
	}
	if task := submit(zoneID, "delete", request(zoneID, newID, "")); task.State != "failed" || mutations != 4 {
		t.Fatal("uncertain delete replayed")
	}
	if task := submit(zoneID, "acknowledge", request(zoneID, "", "")); task.State != "failed" || mutations != 4 {
		t.Fatal("accepted unreadable state")
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.19.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RestoreBackup(ctx, packed); err != nil {
		t.Fatal(err)
	}
	cfg := a.Config()
	cfg.SchemaVersion = 8
	files["config.json"], _ = json.Marshal(cfg)
	incompatible, _ := backup.Pack(files, "v0.18.0")
	if _, err := a.ValidateBackup(incompatible); err == nil {
		t.Fatal("access intent accepted in old schema backup")
	}
	mode = ""
	if snapshot = refresh("workers-dev"); snapshot.Record.AccessIntent == nil {
		t.Fatal("wrong scope cleared pending intent")
	}
	if task := submit(zoneID, "acknowledge", request(zoneID, "", "")); task.State != "succeeded" || mutations != 4 {
		t.Fatalf("readonly acknowledge failed: %+v", task)
	}
	mode = "lost-response"
	refresh(zoneID)
	if task := submit(zoneID, "delete", request(zoneID, newID, "")); task.State != "succeeded" || mutations != 5 || len(routes) != 2 {
		t.Fatal("delete not verified")
	}
	beforeZoneReads := zoneReads
	snapshot = refresh("workers-dev")
	if snapshot.Dev.Hostname != "fixture-worker.test-account.workers.dev" {
		t.Fatal("wrong workers.dev address")
	}
	enabled, previews := false, true
	body := request("workers-dev", "", "")
	body.Enabled, body.Previews = &enabled, &previews
	if task := submit("workers-dev", "configure", body); task.State != "succeeded" || mutations != 6 || dev["enabled"] || !dev["previews_enabled"] {
		t.Fatalf("dev toggle failed: %+v", task)
	}
	if zoneReads != beforeZoneReads {
		t.Fatal("workers.dev requires zone permissions")
	}
	if task := submit("workers-dev", "configure", body); task.State != "failed" || mutations != 6 {
		t.Fatal("stale dev state accepted")
	}
	refresh("workers-dev")
	body = request("workers-dev", "", "")
	enabled, previews = true, false
	body.Enabled, body.Previews = &enabled, &previews
	mode = "unknown"
	if task := submit("workers-dev", "configure", body); task.State != "partial" || mutations != 7 {
		t.Fatal("dev unknown state lost")
	}
	mode = ""
	if snapshot = refresh(zoneID); snapshot.Record.AccessIntent == nil {
		t.Fatal("route refresh cleared dev intent")
	}
	dev["enabled"], dev["previews_enabled"] = true, false
	if snapshot = refresh("workers-dev"); snapshot.Record.AccessIntent != nil || snapshot.Record.Schema != 6 || mutations != 7 {
		t.Fatal("dev readonly recovery failed")
	}
	// Malformed booleans must never silently disable both entrypoints.
	response := call(s, "POST", base+"workers-dev/configure", `{"confirmName":"fixture-worker","revision":1,"fingerprint":"`+strings.Repeat("a", 64)+`","enabled":false}`, cookie, csrf, "http://panel.test")
	if response.Code != 400 || mutations != 7 {
		t.Fatal("missing preview flag accepted")
	}
}
