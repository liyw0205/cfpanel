package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestResourceLifecycleConfirmationReferencesAndUnknownRecovery(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	ctx := context.Background()
	accountID, token := strings.Repeat("c", 32), "resource-lifecycle-fixture-token"
	base := "/api/apps/accounts/legacy/resources"
	entryID := strings.Repeat("e", 24)
	var resource cloudflareapi.WorkerResource
	present, workerRef, versionRef, pagesRef, functionsHistory, failPages, failVerify := true, false, false, false, false, false, false
	mode, deletes, reads := "normal", 0, 0
	replaceOnScan := false
	wire := func() map[string]string {
		switch resource.Type {
		case "kv_namespace":
			return map[string]string{"id": resource.ID, "title": resource.Name}
		case "d1":
			return map[string]string{"uuid": resource.ID, "name": resource.Name}
		default:
			return map[string]string{"name": resource.Name, "jurisdiction": resource.Jurisdiction, "creation_date": resource.CreatedAt}
		}
	}
	upstream := httptest.NewServer(legacyWorkerDiscoveryFixture(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || !strings.HasPrefix(r.URL.Path, "/accounts/"+accountID+"/") {
			t.Error("wrong resource token/account")
			w.WriteHeader(403)
			return
		}
		respond := func(result any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result}) }
		if r.Method == http.MethodGet {
			reads++
		}
		if strings.HasSuffix(r.URL.Path, "/workers/scripts") {
			items := []map[string]string{}
			if workerRef || versionRef {
				items = append(items, map[string]string{"id": "consumer", "tag": "worker-tag"})
			}
			respond(items)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/settings") {
			bindings := []map[string]string{{"name": "SECRET", "type": "secret_text", "text": "never-expose-fixture"}}
			if workerRef {
				bindings = append(bindings, map[string]string{"name": "DATA", "type": "kv_namespace", "namespace_id": resource.ID})
			}
			respond(map[string]any{"bindings": bindings})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/versions") {
			respond(map[string]any{"items": []map[string]string{{"id": "version-1"}}})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/versions/version-1") {
			bindings := []map[string]string{}
			if versionRef {
				bindings = append(bindings, map[string]string{"name": "OLD_DATA", "type": "kv_namespace", "namespace_id": resource.ID})
			}
			respond(map[string]any{"id": "version-1", "resources": map[string]any{"bindings": bindings}})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/pages/projects") {
			if replaceOnScan {
				resource.CreatedAt = "2026-12-09T00:00:01Z"
				replaceOnScan = false
			}
			if failPages {
				w.WriteHeader(403)
				_, _ = fmt.Fprint(w, `{"success":false}`)
				return
			}
			items := []map[string]string{}
			if pagesRef || functionsHistory {
				items = append(items, map[string]string{"name": "site"})
			}
			respond(items)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/pages/projects/site") {
			configs := map[string]any{"production": map[string]any{}, "preview": map[string]any{}}
			if pagesRef {
				for _, env := range []string{"production", "preview"} {
					configs[env] = map[string]any{"kv_namespaces": map[string]any{"DATA": map[string]string{"namespace_id": resource.ID}}}
				}
			}
			respond(map[string]any{"id": "project-1", "name": "site", "deployment_configs": configs})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/site/deployments") {
			items := []map[string]any{}
			if functionsHistory {
				items = append(items, map[string]any{"id": "deployment-1", "uses_functions": true})
			}
			respond(items)
			return
		}
		if resource.Type == "r2_bucket" && r.Header.Get("cf-r2-jurisdiction") != resource.Jurisdiction {
			t.Error("R2 scope lost")
		}
		if r.Method == http.MethodDelete {
			deletes++
			data, err := a.Store.Read(apps.ResourceCreatePath("legacy"), 256<<10)
			journal, parseErr := apps.ParseResourceCreateFile(apps.ResourceCreatePath("legacy"), data)
			if err != nil || parseErr != nil || journal.Schema != 2 || len(journal.Resources) != 1 || journal.Resources[0].Delete == nil || a.Config().SchemaVersion != 28 {
				t.Error("DELETE preceded durable intent/schema")
			}
			if mode == "rejected" {
				w.WriteHeader(403)
				_, _ = fmt.Fprint(w, `{"success":false}`)
				return
			}
			if mode == "nonempty" {
				w.WriteHeader(400)
				_, _ = fmt.Fprint(w, `{"success":false}`)
				return
			}
			if mode == "lost-present" {
				_, _ = fmt.Fprint(w, `{"success":`)
				return
			}
			present = false
			respond(nil)
			return
		}
		if r.Method != http.MethodGet {
			t.Error("unexpected resource mutation")
			w.WriteHeader(405)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/"+resource.ID) {
			if !present {
				w.WriteHeader(404)
				_, _ = fmt.Fprint(w, `{"success":false}`)
				return
			}
			respond(wire())
			return
		}
		if failVerify {
			w.WriteHeader(503)
			_, _ = fmt.Fprint(w, `{"success":false}`)
			return
		}
		items := []map[string]string{}
		if present {
			items = append(items, wire())
		}
		if resource.Type == "r2_bucket" {
			respond(map[string]any{"buckets": items})
		} else {
			respond(items)
		}
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(ctx, "legacy", accountID, token, "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	if err := a.Apps.BeforeResourceInventory(); err != nil {
		t.Fatal(err)
	}
	seed := func(kind string) apps.ManagedResource {
		t.Helper()
		resource = cloudflareapi.WorkerResource{Type: kind, ID: strings.Repeat("a", 32), Name: "data", CreatedAt: ""}
		if kind == "d1" {
			resource.ID = "11111111-2222-3333-4444-555555555555"
		}
		if kind == "r2_bucket" {
			resource.ID = "data-bucket"
			resource.Name = resource.ID
			resource.Jurisdiction = "eu"
			resource.CreatedAt = "2026-12-09T00:00:00Z"
		}
		entry := apps.ManagedResource{ID: entryID, Provider: "workers", Ownership: "created", Resource: resource, Revision: 1, CreatedAt: time.Now().UTC()}
		file := apps.ResourceCreateFile{Schema: 2, ProfileID: "legacy", AccountID: accountID, Items: []apps.ResourceCreateIntent{}, Resources: []apps.ManagedResource{entry}}
		if err := a.Store.WriteJSON(apps.ResourceCreatePath("legacy"), file); err != nil {
			t.Fatal(err)
		}
		present = true
		workerRef = false
		versionRef = false
		pagesRef = false
		functionsHistory = false
		failPages = false
		failVerify = false
		mode = "normal"
		return entry
	}
	submit := func(path string, body any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, http.MethodPost, path, string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("resource submission %d %s", response.Code, response.Body)
		}
		var task tasks.Task
		_ = json.Unmarshal(response.Body.Bytes(), &task)
		return waitForTask(t, a.Tasks, task.ID)
	}
	current := func() apps.ManagedResource {
		t.Helper()
		items, err := a.Apps.ManagedResources("legacy")
		if err != nil || len(items) != 1 {
			t.Fatal("missing resource inventory", err)
		}
		return items[0]
	}
	preview := func() apps.ResourceDeletePreview {
		t.Helper()
		entry := current()
		task := submit(base+"/managed/"+entryID+"/preview", apps.ResourceActionRequest{Revision: entry.Revision})
		if task.State != "succeeded" {
			t.Fatalf("resource preview %+v", task)
		}
		data, _ := json.Marshal(task.Result["preview"])
		var result apps.ResourceDeletePreview
		_ = json.Unmarshal(data, &result)
		if strings.Contains(string(data), token) || strings.Contains(string(data), "never-expose-fixture") {
			t.Fatal("preview leaks credentials")
		}
		return result
	}
	deleteRequest := func(p apps.ResourceDeletePreview) apps.ResourceActionRequest {
		return apps.ResourceActionRequest{Revision: p.Record.Revision, ConfirmName: p.Record.Resource.Name, Fingerprint: p.Fingerprint, ConfirmDataLoss: true, ConfirmScope: true}
	}
	for _, kind := range []string{"kv_namespace", "d1", "r2_bucket"} {
		seed(kind)
		p := preview()
		if !p.ScanComplete || len(p.Blockers) != 0 {
			t.Fatal("unshared owned resource blocked", p)
		}
		request := deleteRequest(p)
		request.ConfirmScope = false
		body, _ := json.Marshal(request)
		before := deletes
		if response := call(s, "POST", base+"/managed/"+entryID+"/delete", string(body), cookie, csrf, "http://panel.test"); response.Code != 400 || deletes != before {
			t.Fatal("unconfirmed deletion accepted")
		}
		request.ConfirmScope = true
		if result := submit(base+"/managed/"+entryID+"/delete", request); result.State != "succeeded" || result.Result["resourceDeleted"] != true || deletes != before+1 {
			t.Fatalf("resource deletion %+v", result)
		}
		if items, err := a.Apps.ManagedResources("legacy"); err != nil || len(items) != 0 {
			t.Fatal("verified deletion retained inventory", err)
		}
	}
	for _, kind := range []string{"worker", "version", "pages", "functions", "permission", "replacement"} {
		seed("kv_namespace")
		switch kind {
		case "worker":
			workerRef = true
		case "version":
			versionRef = true
		case "pages":
			pagesRef = true
		case "functions":
			functionsHistory = true
		case "permission":
			failPages = true
		case "replacement":
			resource.Name = "changed-name"
		}
		p := preview()
		before := deletes
		if len(p.Blockers) == 0 {
			t.Fatal("unsafe deletion preview not blocked", kind)
		}
		if result := submit(base+"/managed/"+entryID+"/delete", deleteRequest(p)); result.State != "failed" || deletes != before {
			t.Fatal("unsafe resource deleted", kind, result)
		}
		if kind == "pages" && len(p.References) != 2 {
			t.Fatal("Pages production/preview reference missing")
		}
		if kind == "version" && (len(p.References) != 1 || p.References[0].VersionID != "version-1") {
			t.Fatal("historical Worker binding missing")
		}
	}
	seed("r2_bucket")
	p := preview()
	before := deletes
	resource.CreatedAt = "2026-12-09T00:00:01Z"
	if result := submit(base+"/managed/"+entryID+"/delete", deleteRequest(p)); result.State != "failed" || deletes != before {
		t.Fatal("R2 replacement after preview deleted", result)
	}
	seed("kv_namespace")
	p = preview()
	workerRef = true
	if result := submit(base+"/managed/"+entryID+"/delete", deleteRequest(p)); result.State != "failed" || deletes != before {
		t.Fatal("reference added after preview deleted", result)
	}
	seed("kv_namespace")
	p = preview()
	request := deleteRequest(p)
	request.Fingerprint = strings.Repeat("0", 64)
	if result := submit(base+"/managed/"+entryID+"/delete", request); result.State != "failed" || deletes != before {
		t.Fatal("stale preview deleted resource", result)
	}
	seed("r2_bucket")
	p = preview()
	replaceOnScan = true
	if result := submit(base+"/managed/"+entryID+"/delete", deleteRequest(p)); result.State != "failed" || deletes != before {
		t.Fatal("R2 replacement during reference scan deleted", result)
	}
	seed("r2_bucket")
	resource.CreatedAt = "2026-12-09T00:00:01Z"
	if p := preview(); len(p.Blockers) == 0 {
		t.Fatal("same-name R2 replacement accepted")
	}
	seed("r2_bucket")
	p = preview()
	mode = "nonempty"
	before = deletes
	if result := submit(base+"/managed/"+entryID+"/delete", deleteRequest(p)); result.State != "failed" || result.Result["verifyRequired"] != false || current().Delete != nil || deletes != before+1 {
		t.Fatal("nonempty R2 deletion was forced or retained unknown lock", result)
	}
	seed("kv_namespace")
	p = preview()
	failVerify = true
	before = deletes
	result := submit(base+"/managed/"+entryID+"/delete", deleteRequest(p))
	if result.Result["verifyRequired"] != true || current().Delete == nil || deletes != before+1 {
		t.Fatal("unknown delete lost intent", result)
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.43.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatal("resource inventory ZIP rejected", err)
	}
	if err := a.RestoreBackup(ctx, packed); !errors.Is(err, apps.ErrResourceDeletePending) {
		t.Fatal("restore discarded pending deletion", err)
	}
	cfg := a.Config()
	cfg.SchemaVersion = 27
	files["config.json"], _ = json.Marshal(cfg)
	old, _ := backup.Pack(files, "v0.42.0")
	if _, err := a.ValidateBackup(old); err == nil {
		t.Fatal("inventory accepted without schema28")
	}
	failVerify = false
	entry := current()
	if result := submit(base+"/managed/"+entryID+"/verify", apps.ResourceActionRequest{Revision: entry.Revision, ConfirmName: entry.Resource.Name}); result.Result["resourceDeleted"] != true || deletes != before+1 {
		t.Fatal("readonly verification replayed DELETE", result)
	}
	if err := a.RestoreBackup(ctx, packed); err != nil {
		t.Fatal("pending inventory ZIP could not restore", err)
	}
	if current().Delete == nil || deletes != before+1 {
		t.Fatal("restoration lost intent or changed cloud")
	}
	entry = current()
	_ = submit(base+"/managed/"+entryID+"/verify", apps.ResourceActionRequest{Revision: entry.Revision, ConfirmName: entry.Resource.Name})
	seed("kv_namespace")
	p = preview()
	mode = "lost-present"
	before = deletes
	_ = submit(base+"/managed/"+entryID+"/delete", deleteRequest(p))
	entry = current()
	_ = submit(base+"/managed/"+entryID+"/delete", apps.ResourceActionRequest{Revision: entry.Revision, ConfirmName: entry.Resource.Name, Fingerprint: p.Fingerprint, ConfirmDataLoss: true, ConfirmScope: true})
	if deletes != before+1 {
		t.Fatal("unknown DELETE repeated")
	}
	request = apps.ResourceActionRequest{Revision: entry.Revision, ConfirmName: entry.Resource.Name}
	if result := submit(base+"/managed/"+entryID+"/verify", request); result.Result["outcome"] != "present" || current().Delete == nil {
		t.Fatal("present resource implicitly accepted", result)
	}
	request.AcceptPresent = true
	if result := submit(base+"/managed/"+entryID+"/verify", request); result.Result["acceptedPresent"] != true || current().Delete != nil || deletes != before+1 {
		t.Fatal("explicit present acknowledgement replayed DELETE", result)
	}
	if err := a.Apps.CheckAccountUnused("legacy"); !errors.Is(err, apps.ErrAccountInUse) {
		t.Fatal("account deletion dropped ownership", err)
	}
	entry = current()
	beforeReads := reads
	if result := submit(base+"/managed/"+entryID+"/forget", apps.ResourceActionRequest{Revision: entry.Revision, ConfirmName: entry.Resource.Name}); result.Result["forgotten"] != true || reads != beforeReads || deletes != before+1 || !present {
		t.Fatal("forget modified remote resource", result)
	}
	result = submit(base+"/register", apps.ResourceRegisterRequest{Provider: "workers", Type: resource.Type, ResourceID: resource.ID, ConfirmName: resource.Name})
	data, _ := json.Marshal(result.Result["record"])
	var registered apps.ManagedResource
	_ = json.Unmarshal(data, &registered)
	if result.Result["registered"] != true || registered.Ownership != "referenced" || deletes != before+1 {
		t.Fatal("existing resource acquired ownership", result)
	}
	if response := call(s, "GET", base+"/managed", "", nil, "", ""); response.Code != 401 {
		t.Fatal("inventory lacks authentication")
	}
	if response := call(s, "POST", base+"/managed/"+entryID+"/preview", `{"revision":1}`, cookie, "", "http://panel.test"); response.Code != 403 {
		t.Fatal("preview lacks CSRF protection")
	}
}
