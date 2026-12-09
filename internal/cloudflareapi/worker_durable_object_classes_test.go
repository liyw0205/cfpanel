package cloudflareapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkerSQLiteClassesPreserveBundleServicesAndAssets(t *testing.T) {
	classes := []WorkerDurableObjectClass{{Name: "ROOM", ClassName: "ChatRoom"}}
	assets := assetsFixture()
	bindings := []UploadBinding{{Name: "API", Type: "service", Service: "api-worker"}, {Name: "STORE", Type: "kv_namespace", Resource: strings.Repeat("c", 32)}}
	bundle := SingleWorkerBundle("index.js", "export class ChatRoom {}")
	bundle.Modules = append(bundle.Modules, WorkerModule{Name: "data.txt", Type: "text", Content: []byte("fixture")})
	writes := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writes++
		if r.Method != http.MethodPut || !strings.HasSuffix(r.URL.Path, "/scripts/rooms") || r.Header.Get("If-None-Match") != "*" {
			t.Error("conditional script upload missing")
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Error(err)
			return
		}
		part, err := reader.NextPart()
		if err != nil {
			t.Error(err)
			return
		}
		var metadata struct {
			MainModule string `json:"main_module"`
			Assets     struct {
				JWT string `json:"jwt"`
			} `json:"assets"`
			Bindings []map[string]string          `json:"bindings"`
			Exports  map[string]map[string]string `json:"exports"`
		}
		if json.NewDecoder(part).Decode(&metadata) != nil || metadata.MainModule != "index.js" || metadata.Assets.JWT != "fixture-assets-jwt" || len(metadata.Bindings) != 4 || metadata.Bindings[0]["service"] != "api-worker" || metadata.Bindings[1]["namespace_id"] != strings.Repeat("c", 32) || metadata.Bindings[2]["name"] != "ASSETS" || metadata.Bindings[3]["class_name"] != "ChatRoom" || metadata.Exports["ChatRoom"]["storage"] != "sqlite" {
			t.Error("bundle/assets/resource/service metadata lost")
		}
		for _, module := range bundle.Modules {
			part, err := reader.NextPart()
			if err != nil {
				t.Error(err)
				return
			}
			data, _ := io.ReadAll(part)
			if part.FormName() != module.Name || string(data) != string(module.Content) {
				t.Error("module lost/altered")
			}
		}
		receipt := classReceipt(t)
		receipt.Warnings = []WorkerExportsNotice{{Class: "ChatRoom", Message: "fixture-token fixture-assets-jwt", Scenario: "fixture_warning"}}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]any{"exports_reconciliation": receipt}})
	}))
	defer upstream.Close()
	client := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
	if receipt, err := client.CreateWorkerBundleWithDurableObjects(context.Background(), "fixture-token", strings.Repeat("a", 32), "rooms", bundle, "2026-01-01", nil, bindings, &assets, "fixture-assets-jwt", classes); err != nil || receipt == nil || writes != 1 || strings.Contains(receipt.Warnings[0].Message, "fixture-") {
		t.Fatal(receipt, err, writes)
	}
	classes[0].Name = "ASSETS"
	if _, err := client.CreateWorkerBundleWithDurableObjects(context.Background(), "fixture-token", strings.Repeat("a", 32), "rooms", bundle, "2026-01-01", nil, bindings, &assets, "fixture-assets-jwt", classes); err == nil || writes != 1 {
		t.Fatal("conflicting assets reached upload")
	}
}

func classReceipt(t *testing.T) *WorkerExportsReconciliation {
	t.Helper()
	var receipt WorkerExportsReconciliation
	if err := json.Unmarshal([]byte(`{"created":["ChatRoom"],"updated":[],"deleted":[],"renamed":[],"transferred":[],"transfer_pending":[],"warnings":[],"info":[],"removable_entries":[]}`), &receipt); err != nil {
		t.Fatal(err)
	}
	return &receipt
}

func TestWorkerDurableObjectClassValidation(t *testing.T) {
	for _, name := range []string{"ChatRoom", "$Room", "Room" + strings.Repeat("x", 124)} {
		if err := ValidateWorkerDurableObjectClasses([]WorkerDurableObjectClass{{Name: "ROOM", ClassName: name}}, nil, ""); err != nil {
			t.Fatal(name, err)
		}
	}
	for _, classes := range [][]WorkerDurableObjectClass{
		{{Name: "$ROOM", ClassName: "ChatRoom"}},
		{{Name: "ROOM", ClassName: "Room\n"}},
		{{Name: "ROOM", ClassName: strings.Repeat("x", 129)}},
		{{Name: "ROOM", ClassName: "ChatRoom"}, {Name: "ROOM", ClassName: "Other"}},
		{{Name: "ROOM", ClassName: "ChatRoom"}, {Name: "OTHER", ClassName: "ChatRoom"}},
	} {
		if ValidateWorkerDurableObjectClasses(classes, nil, "") == nil {
			t.Fatal("invalid classes accepted", classes)
		}
	}
	classes := []WorkerDurableObjectClass{{Name: "ROOM", ClassName: "ChatRoom"}}
	if ValidateWorkerDurableObjectClasses(classes, []UploadBinding{{Name: "ROOM"}}, "") == nil || ValidateWorkerDurableObjectClasses(classes, nil, "ROOM") == nil || ValidateWorkerDurableObjectClasses(classes, make([]UploadBinding, 100), "") == nil {
		t.Fatal("binding conflict or limit ignored")
	}
}

func TestWorkerExportsReceiptRequiresExactNonDestructiveCreation(t *testing.T) {
	classes := []WorkerDurableObjectClass{{Name: "ROOM", ClassName: "ChatRoom"}}
	if !ValidWorkerExportsReconciliation(classReceipt(t), classes) {
		t.Fatal("valid creation receipt refused")
	}
	for _, mutate := range []func(*WorkerExportsReconciliation){
		func(r *WorkerExportsReconciliation) { r.Created = []string{"Other"} },
		func(r *WorkerExportsReconciliation) { r.Updated = []string{"ChatRoom"} },
		func(r *WorkerExportsReconciliation) { r.Deleted = []string{"Other"} },
		func(r *WorkerExportsReconciliation) { r.Info = nil },
		func(r *WorkerExportsReconciliation) { r.TransferPending = []json.RawMessage{json.RawMessage(`{}`)} },
		func(r *WorkerExportsReconciliation) { r.RemovableEntries = []string{"Other"} },
		func(r *WorkerExportsReconciliation) { r.Warnings = []WorkerExportsNotice{{Class: "ChatRoom"}} },
		func(r *WorkerExportsReconciliation) {
			r.Warnings = []WorkerExportsNotice{{Class: "ChatRoom", Message: strings.Repeat("x", 4097), Scenario: "notice"}}
		},
	} {
		receipt := classReceipt(t)
		mutate(receipt)
		if ValidWorkerExportsReconciliation(receipt, classes) {
			t.Fatal("unverified or destructive receipt accepted", receipt)
		}
	}
	receipt := classReceipt(t)
	receipt.Warnings = []WorkerExportsNotice{{Class: "ChatRoom", Message: "fixture advisory token secret jwt", Scenario: "fixture_warning"}}
	if !ValidWorkerExportsReconciliation(receipt, classes) {
		t.Fatal("bounded advisory lost")
	}
	redactWorkerExportsNotices(receipt, "token", "jwt", []UploadBinding{{Type: "secret_text", Value: "secret"}})
	if strings.Contains(receipt.Warnings[0].Message, "token") || strings.Contains(receipt.Warnings[0].Message, "secret") || strings.Contains(receipt.Warnings[0].Message, "jwt") || !ValidWorkerExportsReconciliation(receipt, classes) {
		t.Fatal("advisory echoed credentials")
	}
}
