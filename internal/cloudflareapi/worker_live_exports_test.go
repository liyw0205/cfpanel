package cloudflareapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func withWorkerExports(t *testing.T, state WorkerEditState, exports string) WorkerEditState {
	t.Helper()
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(state.Worker.Settings, &settings); err != nil {
		t.Fatal(err)
	}
	settings["exports"] = json.RawMessage(exports)
	var err error
	state.Worker.Settings, err = json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestWorkerUpdatePreservesLiveExports(t *testing.T) {
	exports := `{"ChatRoom":{"type":"durable-object","storage":"sqlite"},"OldRoom":{"type":"durable-object","state":"created","storage":"legacy-kv"},"default":{"type":"worker","cache":{"enabled":false}},"Admin":{"type":"worker"}}`
	state := withWorkerExports(t, updateFixture(), exports)
	plan, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Source: &state.Source})
	if err != nil {
		t.Fatalf("an existing live-export Worker cannot be edited: %v", err)
	}
	if workerDigest(plan.metadata["exports"]) != workerDigest(json.RawMessage(exports)) {
		t.Fatal("live exports were omitted or changed")
	}
	if !WorkerUpdateMatches(state, plan.SourceSHA256, plan.SettingsSHA256) {
		t.Fatal("unchanged full settings did not verify")
	}
	for _, changed := range []string{
		strings.Replace(exports, `"storage":"sqlite"`, `"storage":"legacy-kv"`, 1),
		strings.Replace(exports, `"enabled":false`, `"enabled":true`, 1),
		strings.Replace(exports, `"ChatRoom"`, `"OtherRoom"`, 1),
	} {
		if WorkerUpdateMatches(withWorkerExports(t, state, changed), plan.SourceSHA256, plan.SettingsSHA256) {
			t.Fatal("live export drift was hidden")
		}
	}
}

func TestWorkerLiveExportsRejectsUnsupportedLifecycleWithoutDroppingFields(t *testing.T) {
	for _, exports := range []string{
		`null`, `[]`, `{"Room":null}`,
		`{"Room":{"type":"durable-object","state":"deleted"}}`,
		`{"Room":{"type":"durable-object","state":"renamed","renamed_to":"Other"}}`,
		`{"Room":{"type":"durable-object","state":"transferred","transferred_to":"other"}}`,
		`{"Room":{"type":"durable-object","state":"expecting-transfer","storage":"sqlite","transfer_from":"other"}}`,
		`{"Room":{"type":"durable-object","storage":"sqlite","container":"container"}}`,
		`{"Room":{"type":"durable-object","storage":"sqlite","future":true}}`,
		`{"Room":{"type":"durable-object","storage":"sqlite","state":null}}`,
		`{"Room":{"type":"durable-object","storage":"sqlite","state":""}}`,
		`{"Room":{"type":"durable-object","storage":"sqlite","cache":{"enabled":true}}}`,
		`{"Room":{"type":"durable-object","storage":"future"}}`,
		`{"Room":{"type":"worker","state":"created"}}`,
		`{"Room":{"type":"worker","storage":"sqlite"}}`,
		`{"default":{"type":"worker","cache":{}}}`,
		`{"default":{"type":"worker","cache":{"enabled":null}}}`,
		`{"default":{"type":"worker","cache":{"enabled":false,"future":true}}}`,
		`{"default":{"type":"worker","cache":null}}`,
		`{"Room":{"type":"future"}}`,
		`{"invalid-name":{"type":"worker"}}`,
	} {
		state := withWorkerExports(t, updateFixture(), exports)
		if _, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Source: &state.Source}); !errors.Is(err, ErrWorkerUpdateUnsupported) {
			t.Fatalf("unsupported declaration accepted: %s %v", exports, err)
		}
	}
	exports := map[string]WorkerLiveExport{}
	for i := 0; i < 101; i++ {
		exports[fmt.Sprintf("Room%d", i)] = WorkerLiveExport{Type: "worker"}
	}
	if ValidWorkerLiveExports(exports) {
		t.Fatal("more than 100 exports accepted")
	}
	delete(exports, "Room100")
	if !ValidWorkerLiveExports(exports) {
		t.Fatal("100 exports rejected")
	}
	state := withWorkerExports(t, updateFixture(), `{}`)
	if plan, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Source: &state.Source}); err != nil || plan.LiveExports == nil {
		t.Fatal("empty exports presence lost", err)
	}
}

func TestWorkerLiveExportsUploadRequiresNonMutatingReceiptAndRedactsNotices(t *testing.T) {
	for _, mode := range []string{"success", "missing", "created", "updated", "deleted", "incomplete"} {
		t.Run(mode, func(t *testing.T) {
			state := withWorkerExports(t, updateFixture(), `{"ChatRoom":{"type":"durable-object","storage":"sqlite"}}`)
			plan, err := PrepareWorkerUpdate(state, WorkerUpdateInput{Bindings: []WorkerBindingChange{{Name: "KEY", Action: "set", Type: "secret_text", Value: "fixture-new-secret"}}})
			if err != nil {
				t.Fatal(err)
			}
			writes := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writes++
				if r.Method != http.MethodPut || r.URL.Query().Get("bindings_inherit") != "strict" || r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Match") != "" {
					t.Error("ordinary update upload contract changed")
				}
				reader, _ := r.MultipartReader()
				part, _ := reader.NextPart()
				var metadata map[string]json.RawMessage
				if json.NewDecoder(part).Decode(&metadata) != nil || workerDigest(metadata["exports"]) != workerDigest(stateExports(t, state)) || metadata["migrations"] != nil {
					t.Error("exports lost or migrations introduced")
				}
				if mode == "missing" {
					_, _ = io.WriteString(w, `{"success":true,"result":{}}`)
					return
				}
				receipt := classReceipt(t)
				receipt.Created = []string{}
				receipt.Warnings = []WorkerExportsNotice{{Class: "ChatRoom", Message: "fixture-token fixture-new-secret fixture-assets-jwt", Scenario: "fixture_warning"}}
				switch mode {
				case "created":
					receipt.Created = []string{"ChatRoom"}
				case "updated":
					receipt.Updated = []string{"ChatRoom"}
				case "deleted":
					receipt.Deleted = []string{"ChatRoom"}
				case "incomplete":
					receipt.TransferPending = nil
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"exports_reconciliation": receipt}})
			}))
			defer upstream.Close()
			client := New()
			client.BaseURL = upstream.URL
			receipt, err := client.UploadWorkerUpdateWithExports(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture", plan, "fixture-assets-jwt")
			if mode == "success" {
				data, _ := json.Marshal(receipt)
				if err != nil || !ValidWorkerPreservedExportsReconciliation(receipt, plan.LiveExports) || strings.Contains(string(data), "fixture-token") || strings.Contains(string(data), "fixture-new-secret") || strings.Contains(string(data), "fixture-assets-jwt") {
					t.Fatal("receipt was rejected or exposed secrets", err)
				}
			} else {
				var apiError *Error
				if err == nil || receipt != nil || !errors.As(err, &apiError) || !apiError.InvalidResponse {
					t.Fatal("invalid receipt treated as accepted", receipt, err)
				}
			}
			if writes != 1 {
				t.Fatal("update was replayed", writes)
			}
		})
	}
}

func stateExports(t *testing.T, state WorkerEditState) json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(state.Worker.Settings, &fields); err != nil {
		t.Fatal(err)
	}
	return fields["exports"]
}

func TestWorkerLiveNamespacesMustRemainExistingWithSameStorageAndIdentity(t *testing.T) {
	exports := map[string]WorkerLiveExport{"ChatRoom": {Type: "durable-object", Storage: "sqlite"}, "OldRoom": {Type: "durable-object", Storage: "legacy-kv"}, "default": {Type: "worker"}}
	items := []WorkerNamespace{{ID: strings.Repeat("a", 32), Script: "fixture", Class: "ChatRoom", UseSQLite: true}, {ID: strings.Repeat("b", 32), Script: "fixture", Class: "OldRoom"}}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/durable_objects/namespaces") {
			t.Error("namespace verification mutated resources")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": items})
	}))
	defer upstream.Close()
	client := New()
	client.BaseURL = upstream.URL
	expected, err := client.ReadWorkerLiveNamespaces(context.Background(), "fixture", strings.Repeat("c", 32), "fixture", exports)
	if err != nil || len(expected) != 2 {
		t.Fatal("existing classes not found", expected, err)
	}
	for _, mode := range []string{"missing", "sqlite", "owner", "duplicate", "identity"} {
		original := append([]WorkerNamespace(nil), items...)
		switch mode {
		case "missing":
			items = items[:1]
		case "sqlite":
			items[0].UseSQLite = false
		case "owner":
			items[0].Script = "other"
		case "duplicate":
			items = append(items, WorkerNamespace{ID: strings.Repeat("d", 32), Script: "fixture", Class: "ChatRoom", UseSQLite: true})
		case "identity":
			items[0].ID = strings.Repeat("e", 32)
		}
		if err := client.VerifyWorkerLiveNamespaces(context.Background(), "fixture", strings.Repeat("c", 32), "fixture", exports, expected); err == nil {
			t.Fatal("namespace drift hidden", mode)
		}
		items = original
	}
}
