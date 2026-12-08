package cloudflareapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResourceAbsenceRequiresCompleteList(t *testing.T) {
	for _, kind := range []string{"kv_namespace", "d1", "r2_bucket"} {
		t.Run(kind, func(t *testing.T) {
			body := `{"success":true,"result":null}`
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			defer upstream.Close()
			client := New()
			client.BaseURL = upstream.URL
			for _, invalid := range []string{`{"success":true,"result":null}`, `{"success":true}`, `{"success":true,"result":[],"result_info":{"cursor":"unread"}}`} {
				body = invalid
				if items, err := client.ListWorkerResources(context.Background(), "fixture-token", strings.Repeat("a", 32), kind, ""); err == nil || len(items) != 0 {
					t.Fatalf("incomplete %s list treated as absence: %s", kind, invalid)
				}
			}
			body = `{"success":true,"result":[]}`
			if kind == "r2_bucket" {
				body = `{"success":true,"result":{"buckets":[]}}`
			}
			if items, err := client.ListWorkerResources(context.Background(), "fixture-token", strings.Repeat("a", 32), kind, ""); err != nil || len(items) != 0 {
				t.Fatal("valid empty list rejected", err)
			}
		})
	}
}

func TestResourceReferenceParsersRejectIncompleteAndDropSecrets(t *testing.T) {
	id := strings.Repeat("a", 32)
	raw := json.RawMessage(`[{"name":"SECRET","type":"secret_text","text":"do-not-return"},{"name":"DATA","type":"kv_namespace","namespace_id":"` + id + `"}]`)
	items, err := resourceBindings(raw)
	data, _ := json.Marshal(items)
	if err != nil || len(items) != 1 || items[0].Resource != id || strings.Contains(string(data), "do-not-return") {
		t.Fatal("references leaked or lost resource", err)
	}
	for _, raw := range []string{`null`, `{}`, `[]x`, `[{"name":"X","type":"kv_namespace"}]`, `[{"name":"X","type":"plain_text"},{"name":"X","type":"plain_text"}]`, `[{"name":"D","type":"d1","id":"11111111-2222-3333-4444-555555555555","database_id":"22222222-2222-3333-4444-555555555555"}]`} {
		if _, err := resourceBindings(json.RawMessage(raw)); err == nil {
			t.Fatal("invalid bindings accepted", raw)
		}
	}
	for _, raw := range []string{`null`, `{}`, `{"kv_namespaces":{"DATA":{"namespace_id":"` + id + `"}}}`, `{"r2_buckets":{"FILES":{"name":"data-bucket","jurisdiction":"eu"}}}`} {
		items, err := pagesResourceReferences(json.RawMessage(raw))
		if raw == "null" {
			if err == nil {
				t.Fatal("null config accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			if !ValidResourceReference(item.Type, item.Resource, item.Jurisdiction) {
				t.Fatal("invalid page binding")
			}
		}
	}
	for _, raw := range []string{`{"kv_namespaces":null}`, `{"kv_namespaces":[]}`, `{"d1_databases":{"D":{}}}`, `{"r2_buckets":{"R":{"name":"data-bucket","jurisdiction":"elsewhere"}}}`} {
		if _, err := pagesResourceReferences(json.RawMessage(raw)); err == nil {
			t.Fatal("incomplete page references accepted", raw)
		}
	}
}
