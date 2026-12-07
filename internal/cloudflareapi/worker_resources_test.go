package cloudflareapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkerResourceDiscoveryAndAccountScopedVerification(t *testing.T) {
	account := strings.Repeat("a", 32)
	for _, kind := range []string{"kv_namespace", "d1", "r2_bucket"} {
		t.Run(kind, func(t *testing.T) {
			reads := 0
			mode := "success"
			jurisdiction := ""
			if kind == "r2_bucket" {
				jurisdiction = "eu"
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads++
				if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/accounts/"+account+"/") || r.Header.Get("Authorization") != "Bearer fixture-resource-token" || r.Header.Get("cf-r2-jurisdiction") != jurisdiction {
					t.Error("wrong scope, credential, jurisdiction or mutation")
				}
				if mode == "denied" {
					w.WriteHeader(403)
					return
				}
				page := 1
				if r.URL.Query().Get("page") == "2" || r.URL.Query().Get("cursor") == "next cursor/+" {
					page = 2
				}
				if r.URL.Query().Get("per_page") == "" {
					page = 1
				}
				id := fmt.Sprintf("%032d", page)
				item := map[string]string{"id": id, "title": fmt.Sprint("namespace-", page)}
				if kind == "d1" {
					item = map[string]string{"uuid": fmt.Sprintf("00000000-0000-0000-0000-%012d", page), "name": fmt.Sprint("database-", page)}
				}
				if kind == "r2_bucket" {
					item = map[string]string{"name": fmt.Sprint("bucket-", page), "jurisdiction": "eu"}
				}
				if mode == "wrong-scope" {
					item["jurisdiction"] = "default"
				}
				if r.URL.Query().Get("per_page") == "" {
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": item})
					return
				}
				var result any = []map[string]string{item}
				info := map[string]any{"page": page, "total_pages": 2, "total_count": 2}
				if kind == "r2_bucket" {
					result = map[string]any{"buckets": result}
					info = map[string]any{"total_count": 2, "cursor": ""}
					if page == 1 || mode == "repeat" {
						info["cursor"] = "next cursor/+"
					}
				} else if mode == "repeat" {
					info["page"] = 1
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result, "result_info": info})
			}))
			defer upstream.Close()
			client := New()
			client.BaseURL = upstream.URL
			items, err := client.ListWorkerResources(context.Background(), "fixture-resource-token", account, kind, jurisdiction)
			if err != nil || len(items) != 2 || reads != 2 {
				t.Fatalf("pagination: %+v %v, reads %d", items, err, reads)
			}
			binding := UploadBinding{Name: "DATA", Type: kind, Resource: items[0].ID, Jurisdiction: jurisdiction}
			if err := client.VerifyWorkerResources(context.Background(), "fixture-resource-token", account, []UploadBinding{binding, binding}); err != nil || reads != 3 {
				t.Fatalf("reference verification: %v reads %d", err, reads)
			}
			for _, failure := range []string{"repeat", "denied"} {
				mode = failure
				if items, err := client.ListWorkerResources(context.Background(), "fixture-resource-token", account, kind, jurisdiction); err == nil || len(items) != 0 {
					t.Fatalf("partial/unauthorized list accepted: %s", failure)
				}
			}
			if kind == "r2_bucket" {
				mode = "wrong-scope"
				if err := client.VerifyWorkerResources(context.Background(), "fixture-resource-token", account, []UploadBinding{binding}); err == nil {
					t.Fatal("wrong R2 jurisdiction accepted")
				}
			}
		})
	}
}

func TestWorkerResourceEditsPreserveOthersAndNormalizeD1Aliases(t *testing.T) {
	kv := strings.Repeat("b", 32)
	db := "11111111-2222-3333-4444-555555555555"
	state := updateFixture()
	state.Worker.Settings = json.RawMessage(fmt.Sprintf(`{"compatibility_date":"2026-01-01","bindings":[{"name":"KV","type":"kv_namespace","namespace_id":%q},{"name":"DB","type":"d1","id":%q},{"name":"BUCKET","type":"r2_bucket","bucket_name":"old-bucket","jurisdiction":"eu"},{"name":"KEY","type":"secret_text"},{"name":"OPAQUE","type":"future","hidden":"private"}]}`, kv, db))
	input := WorkerUpdateInput{Resources: []WorkerResourceChange{{Name: "KV", Type: "kv_namespace", Action: "delete"}, {Name: "DB", Type: "d1", Action: "set", Resource: db}, {Name: "BUCKET", Type: "r2_bucket", Action: "set", Resource: "new-bucket", Jurisdiction: "eu"}, {Name: "ADDED", Type: "kv_namespace", Action: "set", Resource: kv}}}
	plan, err := PrepareWorkerUpdate(state, input)
	if err != nil {
		t.Fatal(err)
	}
	var bindings []map[string]string
	if err := json.Unmarshal(plan.metadata["bindings"], &bindings); err != nil {
		t.Fatal(err)
	}
	byName := map[string]map[string]string{}
	for _, binding := range bindings {
		byName[binding["name"]] = binding
	}
	if byName["KV"] != nil || byName["DB"]["database_id"] != db || byName["DB"]["id"] != "" || byName["BUCKET"]["jurisdiction"] != "eu" || byName["ADDED"]["namespace_id"] != kv || byName["KEY"]["type"] != "inherit" || byName["OPAQUE"]["type"] != "inherit" {
		t.Fatal("resource intent or inheritance lost")
	}
	for _, idField := range []string{"id", "database_id"} {
		state.Worker.Settings = json.RawMessage(fmt.Sprintf(`{"compatibility_date":"2026-01-01","bindings":[{"name":"DB","type":"d1",%q:%q},{"name":"BUCKET","type":"r2_bucket","bucket_name":"new-bucket","jurisdiction":"eu"},{"name":"ADDED","type":"kv_namespace","namespace_id":%q},{"name":"KEY","type":"secret_text"},{"name":"OPAQUE","type":"future","hidden":"private"}]}`, idField, db, kv))
		if !WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
			t.Fatalf("D1 alias %s did not verify", idField)
		}
		legacy, err := workerSettingsDigestWithAliases(state.Worker.Settings, false)
		if err != nil || !WorkerUpdateMatches(state, plan.SourceSHA256, legacy) {
			t.Fatal("legacy pending digest not supported")
		}
	}
	state.Worker.Settings = json.RawMessage(strings.Replace(string(state.Worker.Settings), `"jurisdiction":"eu"`, `"jurisdiction":"us"`, 1))
	if WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("R2 jurisdiction drift not detected")
	}
	for _, invalid := range []WorkerUpdateInput{
		{Bindings: []WorkerBindingChange{{Name: "KV", Action: "delete"}}, Resources: []WorkerResourceChange{{Name: "KV", Action: "set", Type: "kv_namespace", Resource: kv}}},
		{Resources: []WorkerResourceChange{{Name: "KEY", Action: "delete", Type: "kv_namespace"}}},
		{Resources: []WorkerResourceChange{{Name: "DB", Action: "set", Type: "d1", Resource: "../db"}}},
		{Resources: []WorkerResourceChange{{Name: "DB", Action: "delete", Type: "d1", Resource: db}}},
		{Resources: []WorkerResourceChange{{Name: "OPAQUE", Action: "delete", Type: "kv_namespace"}}},
	} {
		if _, err := PrepareWorkerUpdate(state, invalid); err == nil {
			t.Fatal("ambiguous or unsupported resource edit accepted")
		}
	}
	state.Worker.Settings = json.RawMessage(fmt.Sprintf(`{"compatibility_date":"2026-01-01","bindings":[{"name":"DB","type":"d1","database_id":%q,"future_setting":true}]}`, db))
	if _, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Resources: []WorkerResourceChange{{Name: "DB", Action: "set", Type: "d1", Resource: db}}}); err == nil {
		t.Fatal("unknown binding settings silently removed")
	}
}
