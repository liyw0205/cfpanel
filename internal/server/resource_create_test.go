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

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestCloudflareResourceCreateAndRecovery(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	ctx := context.Background()
	accountID := strings.Repeat("c", 32)
	base := "/api/apps/accounts/legacy/resources"
	token, mode, mutations := "resource-global-token", "success", 0
	resources := map[string][]cloudflareapi.WorkerResource{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || !strings.HasPrefix(r.URL.Path, "/accounts/"+accountID+"/") {
			t.Error("wrong account or effective provider token")
			w.WriteHeader(403)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/workers/scripts") || strings.HasSuffix(r.URL.Path, "/pages/projects") {
			_, _ = fmt.Fprint(w, `{"success":true,"result":[]}`)
			return
		}
		kind, endpoint := "kv_namespace", "/accounts/"+accountID+"/storage/kv/namespaces"
		if strings.Contains(r.URL.Path, "/d1/") {
			kind, endpoint = "d1", "/accounts/"+accountID+"/d1/database"
		} else if strings.Contains(r.URL.Path, "/r2/") {
			kind, endpoint = "r2_bucket", "/accounts/"+accountID+"/r2/buckets"
		}
		scope := kind + ":" + r.Header.Get("cf-r2-jurisdiction")
		view := func(item cloudflareapi.WorkerResource) map[string]string {
			if kind == "kv_namespace" {
				return map[string]string{"id": item.ID, "title": item.Name}
			}
			if kind == "d1" {
				return map[string]string{"uuid": item.ID, "name": item.Name}
			}
			return map[string]string{"name": item.Name, "jurisdiction": item.Jurisdiction, "creation_date": item.CreatedAt}
		}
		if r.Method == http.MethodPost {
			mutations++
			// Read directly: the submitter holds the manager lock until this response.
			data, readErr := a.Store.Read(apps.ResourceCreatePath("legacy"), 256<<10)
			journal, parseErr := apps.ParseResourceCreateFile(apps.ResourceCreatePath("legacy"), data)
			if readErr != nil || parseErr != nil || len(journal.Items) == 0 || a.Config().SchemaVersion != 28 {
				t.Error("POST preceded durable intent/schema")
			}
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("invalid body")
			}
			name := body["name"]
			if kind == "kv_namespace" {
				name = body["title"]
			}
			if len(body) != 1 || name == "" {
				t.Error("unexpected creation fields")
			}
			if mode == "denied" {
				w.WriteHeader(403)
				_, _ = fmt.Fprint(w, `{"success":false,"errors":[{"code":10000}]}`)
				return
			}
			item := cloudflareapi.WorkerResource{Type: kind, ID: fmt.Sprintf("%032x", mutations), Name: name, Jurisdiction: r.Header.Get("cf-r2-jurisdiction")}
			if kind == "d1" {
				item.ID = fmt.Sprintf("%08x-2222-3333-4444-555555555555", mutations)
			}
			if kind == "r2_bucket" {
				item.ID = name
				item.CreatedAt = "2026-12-09T00:00:00Z"
			}
			resources[scope] = append(resources[scope], item)
			if mode == "lost" {
				_, _ = fmt.Fprint(w, `{"success":`)
				return
			}
			metadata := view(item)
			if mode == "missing-generation" {
				delete(metadata, "creation_date")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": metadata})
			return
		}
		if r.Method != http.MethodGet {
			t.Errorf("unexpected mutation %s", r.Method)
			w.WriteHeader(405)
			return
		}
		if r.URL.Path != endpoint {
			if mode == "read-failed" {
				w.WriteHeader(503)
				_, _ = fmt.Fprint(w, `{"success":false}`)
				return
			}
			for _, item := range resources[scope] {
				if strings.HasSuffix(r.URL.Path, "/"+item.ID) {
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": view(item)})
					return
				}
			}
			w.WriteHeader(404)
			_, _ = fmt.Fprint(w, `{"success":false}`)
			return
		}
		items := []map[string]string{}
		for _, item := range resources[scope] {
			items = append(items, view(item))
		}
		var result any = items
		if kind == "r2_bucket" {
			result = map[string]any{"buckets": items}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	if err := a.Apps.Configure(ctx, "legacy", accountID, token, "workers", 0, true); err != nil {
		t.Fatal(err)
	}
	submit := func(path string, body any) tasks.Task {
		t.Helper()
		data, _ := json.Marshal(body)
		response := call(s, http.MethodPost, path, string(data), cookie, csrf, "http://panel.test")
		if response.Code != 202 {
			t.Fatalf("submission: %d %s", response.Code, response.Body)
		}
		var task tasks.Task
		if json.Unmarshal(response.Body.Bytes(), &task) != nil {
			t.Fatal("invalid task")
		}
		return waitForTask(t, a.Tasks, task.ID)
	}
	create := func(kind, name, jurisdiction, provider string) tasks.Task {
		return submit(base, apps.ResourceCreateRequest{Type: kind, Name: name, ConfirmName: name, Jurisdiction: jurisdiction, Provider: provider})
	}
	for _, kind := range []string{"kv_namespace", "d1", "r2_bucket"} {
		jurisdiction := ""
		if kind == "r2_bucket" {
			jurisdiction = "eu"
		}
		if task := create(kind, "new-resource", jurisdiction, "workers"); task.State != "succeeded" || task.Result["resourceVerified"] != true {
			t.Fatalf("create %s: %+v", kind, task)
		}
	}
	if mutations != 3 {
		t.Fatal("resource POST was repeated")
	}
	managed, err := a.Apps.ManagedResources("legacy")
	if err != nil || len(managed) != 3 {
		t.Fatal("created resources lack persistent inventory", err)
	}
	for _, item := range managed {
		if item.Ownership != "created" || item.Revision != 1 {
			t.Fatal("known creation ID lost ownership")
		}
	}
	if task := create("kv_namespace", "new-resource", "", "workers"); task.State != "failed" || mutations != 3 {
		t.Fatal("existing resource was modified")
	}
	mode = "denied"
	if task := create("kv_namespace", "denied-resource", "", "workers"); task.State != "failed" || task.Result["verifyRequired"] != false {
		t.Fatalf("explicit rejection: %+v", task)
	}
	if file, err := a.Apps.ListResourceCreates("legacy"); err != nil || len(file.Items) != 0 {
		t.Fatal("definite rejection retained lock")
	}
	mode = "read-failed"
	task := create("d1", "needs-read", "", "workers")
	if task.Result["verifyRequired"] != true {
		t.Fatalf("read failure lost intent: %+v", task)
	}
	file, _ := a.Apps.ListResourceCreates("legacy")
	if len(file.Items) != 1 || file.Items[0].ResourceID == "" {
		t.Fatal("accepted ID was not persisted")
	}
	mode = "success"
	if result := submit(base+"/resolve", apps.ResourceCreateResolution{IntentID: task.ID, ConfirmName: "needs-read"}); result.State != "succeeded" || result.Result["resourceVerified"] != true {
		t.Fatalf("known-ID recovery: %+v", result)
	}
	mode = "lost"
	task = create("kv_namespace", "lost-resource", "", "workers")
	if task.Result["verifyRequired"] != true {
		t.Fatal("lost POST incorrectly confirmed")
	}
	file, _ = a.Apps.ListResourceCreates("legacy")
	if len(file.Items) != 1 || file.Items[0].ResourceID != "" {
		t.Fatal("lost ID incorrectly inferred")
	}
	before := mutations
	if result := create("kv_namespace", "lost-resource", "", "workers"); result.State != "failed" || mutations != before {
		t.Fatal("unknown create repeated POST")
	}
	files, err := backup.Collect(a.Store)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := backup.Pack(files, "v0.38.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ValidateBackup(packed); err != nil {
		t.Fatal(err)
	}
	if err := a.RestoreBackup(ctx, packed); !errors.Is(err, apps.ErrResourceCreatePending) {
		t.Fatalf("restore discarded current pending intent: %v", err)
	}
	cfg := a.Config()
	cfg.SchemaVersion = 24
	files["config.json"], _ = json.Marshal(cfg)
	old, _ := backup.Pack(files, "v0.37.0")
	if _, err := a.ValidateBackup(old); err == nil {
		t.Fatal("new intent accepted without schema25")
	}
	mode = "success"
	resolution := apps.ResourceCreateResolution{IntentID: task.ID, ConfirmName: "lost-resource"}
	result := submit(base+"/resolve", resolution)
	candidateData, _ := json.Marshal(result.Result["candidates"])
	var candidates []cloudflareapi.WorkerResource
	_ = json.Unmarshal(candidateData, &candidates)
	if result.Result["verifyRequired"] != true || len(candidates) != 1 {
		t.Fatalf("no-ID candidate auto accepted: %+v", result)
	}
	if err := a.Apps.CheckAccountUnused("legacy"); !errors.Is(err, apps.ErrResourceCreatePending) {
		t.Fatal("account deletion lost unknown intent")
	}
	resolution.ResourceID = resources["kv_namespace:"][1].ID
	if result := submit(base+"/resolve", resolution); result.State != "succeeded" || result.Result["accepted"] != true || mutations != before {
		t.Fatalf("explicit acceptance: %+v", result)
	}
	managed, err = a.Apps.ManagedResources("legacy")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range managed {
		if item.Resource.Name == "lost-resource" && item.Ownership != "referenced" {
			t.Fatal("unknown-ID candidate acquired deletion rights")
		}
	}
	if err := a.RestoreBackup(ctx, packed); err != nil {
		t.Fatal(err)
	}
	if file, err := a.Apps.ListResourceCreates("legacy"); err != nil || len(file.Items) != 1 || mutations != before {
		t.Fatal("backup recovery replayed or lost unknown intent")
	}
	resolution.ResourceID, resolution.Abandon = "", true
	if result := submit(base+"/resolve", resolution); result.State != "succeeded" || result.Result["abandoned"] != true {
		t.Fatalf("abandon: %+v", result)
	}
	mode = "read-failed"
	task = create("r2_bucket", "generation-bucket", "eu", "workers")
	if task.Result["verifyRequired"] != true {
		t.Fatal("failed R2 read lost intent")
	}
	index := len(resources["r2_bucket:eu"]) - 1
	resources["r2_bucket:eu"][index].CreatedAt = "2026-12-09T00:00:01Z"
	mode = "success"
	before = mutations
	if result := submit(base+"/resolve", apps.ResourceCreateResolution{IntentID: task.ID, ConfirmName: "generation-bucket"}); result.State != "failed" || mutations != before {
		t.Fatal("R2 replacement acquired ownership during recovery", result)
	}
	resources["r2_bucket:eu"][index].CreatedAt = "2026-12-09T08:00:00+08:00"
	if result := submit(base+"/resolve", apps.ResourceCreateResolution{IntentID: task.ID, ConfirmName: "generation-bucket"}); result.State != "succeeded" || mutations != before {
		t.Fatal("equivalent R2 generation failed recovery", result)
	}
	mode = "missing-generation"
	if result := create("r2_bucket", "unproven-bucket", "eu", "workers"); result.State != "succeeded" {
		t.Fatal("R2 metadata without generation failed safe registration", result)
	}
	managed, err = a.Apps.ManagedResources("legacy")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range managed {
		if entry.Resource.Name == "unproven-bucket" && entry.Ownership != "referenced" {
			t.Fatal("unproven R2 generation acquired deletion rights")
		}
	}
	mode = "success"
	token = "resource-pages-override"
	if err := a.Apps.ConfigureToken(ctx, "legacy", accountID, token, "pages", 0, nil, true, false); err != nil {
		t.Fatal(err)
	}
	if task := create("r2_bucket", "pages-bucket", "us", "pages"); task.State != "succeeded" || task.Result["provider"] != "pages" {
		t.Fatalf("Pages override: %+v", task)
	}
	if response := call(s, http.MethodGet, base+"/intents", "", cookie, csrf, ""); response.Code != 200 || strings.Contains(response.Body.String(), token) {
		t.Fatal("journal exposed token")
	}
	if response := call(s, http.MethodPost, base, `{}`, cookie, csrf, "http://panel.test"); response.Code != 400 {
		t.Fatal("invalid creation made a task")
	}
	if response := call(s, http.MethodGet, base+"/intents", "", nil, "", ""); response.Code != 401 {
		t.Fatal("journal lacks session protection")
	}
}
