package cloudflareapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWorkerSourceHashRequiresExactSingleModule(t *testing.T) {
	source := "export default { fetch() { return new Response('fixture') } }"
	for _, mode := range []string{"javascript", "multipart", "extra-module", "wrong-entry", "json", "denied"} {
		t.Run(mode, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Accept") != "application/javascript" {
					t.Error("source was not requested as raw JavaScript")
				}
				switch mode {
				case "javascript":
					w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
					_, _ = io.WriteString(w, source)
				case "json", "denied":
					w.Header().Set("Content-Type", "application/json")
					if mode == "denied" {
						w.WriteHeader(http.StatusForbidden)
					}
					_, _ = io.WriteString(w, `{"success":true,"result":"private-response"}`)
				default:
					var body bytes.Buffer
					writer := multipart.NewWriter(&body)
					entry := "index.js"
					if mode == "wrong-entry" {
						entry = "other.js"
					}
					part, _ := writer.CreateFormFile(entry, entry)
					_, _ = io.WriteString(part, source)
					if mode == "extra-module" {
						part, _ = writer.CreateFormFile("extra.js", "extra.js")
						_, _ = io.WriteString(part, "export const extra = true")
					}
					_ = writer.Close()
					w.Header().Set("Content-Type", writer.FormDataContentType())
					_, _ = w.Write(body.Bytes())
				}
			}))
			defer server.Close()
			client := New()
			client.BaseURL = server.URL
			digest, err := client.WorkerSourceHash(context.Background(), "fixture-token", strings.Repeat("a", 32), "fixture")
			if mode == "javascript" || mode == "multipart" {
				if err != nil || digest != fmt.Sprintf("%x", sha256.Sum256([]byte(source))) {
					t.Fatalf("source hash: %q %v", digest, err)
				}
			} else if err == nil || digest != "" || strings.Contains(err.Error(), "private-response") {
				t.Fatalf("unexpected source accepted or exposed: %q %v", digest, err)
			}
		})
	}
}

func TestReadWorkerCanonicalFingerprintAndRedactsSensitiveBindings(t *testing.T) {
	accountID := strings.Repeat("a", 32)
	var settingsRead atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/accounts/" + accountID + "/workers/scripts":
			if r.URL.Query().Get("page") != "1" || r.URL.Query().Get("per_page") != "100" {
				t.Errorf("unexpected pagination query: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"fixture-worker","etag":"etag-1","tag":"tag-1","modified_on":"2026-12-01T00:00:00Z","has_modules":true,"has_assets":false}]}`))
		case "/accounts/" + accountID + "/workers/scripts/fixture-worker/settings":
			read := settingsRead.Add(1)
			secret, mode := "hidden-fixture-secret", "safe"
			if read == 2 {
				secret = "different-fixture-secret"
			}
			if read == 3 {
				secret, mode = "third-fixture-secret", "changed"
			}
			if read%2 == 0 {
				_, _ = w.Write([]byte(`{"success":true,"result":{"bindings":[{"name":"MODE","type":"plain_text","text":"` + mode + `"},{"name":"API_KEY","type":"secret_text","text":"` + secret + `"},{"name":"CONFIG","type":"json","json":{"token":"` + secret + `"}},{"name":"DATABASE","type":"d1","id":"db-1"}],"compatibility_flags":["nodejs_compat"],"compatibility_date":"2026-01-01","logpush":false,"tags":["api"],"tail_consumers":[{"service":"logger","environment":"production"}],"observability":{"enabled":true,"head_sampling_rate":0.5,"logs":{"enabled":true,"invocation_logs":false,"persist":false}}}}`))
			} else {
				_, _ = w.Write([]byte(`{"success":true,"result":{"compatibility_date":"2026-01-01","bindings":[{"type":"plain_text","text":"` + mode + `","name":"MODE"},{"type":"secret_text","text":"` + secret + `","name":"API_KEY"},{"json":{"token":"` + secret + `"},"type":"json","name":"CONFIG"},{"id":"db-1","type":"d1","name":"DATABASE"}],"compatibility_flags":["nodejs_compat"],"logpush":false,"tags":["api"],"tail_consumers":[{"service":"logger","environment":"production"}],"observability":{"enabled":true,"head_sampling_rate":0.5,"logs":{"enabled":true,"invocation_logs":false,"persist":false}}}}`))
			}
		default:
			t.Errorf("unexpected API path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := New()
	client.BaseURL = server.URL
	first, err := client.ReadWorker(context.Background(), "fixture-token", accountID, "fixture-worker")
	if err != nil {
		t.Fatal(err)
	}
	second, err := client.ReadWorker(context.Background(), "fixture-token", accountID, "fixture-worker")
	if err != nil {
		t.Fatal(err)
	}
	third, err := client.ReadWorker(context.Background(), "fixture-token", accountID, "fixture-worker")
	if err != nil {
		t.Fatal(err)
	}
	if first.Fingerprint == "" || first.Fingerprint != second.Fingerprint {
		t.Fatalf("settings key order changed the fingerprint: %q != %q", first.Fingerprint, second.Fingerprint)
	}
	if first.Fingerprint == third.Fingerprint {
		t.Fatal("a plain-text variable change was not reflected in the fingerprint")
	}
	if first.Name != "fixture-worker" || first.ETag != "etag-1" || first.CompatibilityDate != "2026-01-01" || len(first.Bindings) != 4 {
		t.Fatalf("worker details incomplete: %+v", first)
	}
	if first.Bindings[0].Text == nil || *first.Bindings[0].Text != "safe" || !first.Bindings[1].Sensitive || first.Bindings[1].Text != nil || !first.Bindings[2].Sensitive || len(first.Bindings[2].Value) != 0 || first.Bindings[3].Resource != "db-1" {
		t.Fatalf("binding view is unsafe or incomplete: %+v", first.Bindings)
	}
	if first.ScriptSettings.Logpush == nil || *first.ScriptSettings.Logpush || first.ScriptSettings.Tags == nil || len(*first.ScriptSettings.Tags) != 1 || (*first.ScriptSettings.Tags)[0] != "api" || first.ScriptSettings.TailConsumers == nil || len(*first.ScriptSettings.TailConsumers) != 1 || (*first.ScriptSettings.TailConsumers)[0].Service != "logger" || first.ScriptSettings.Observability == nil || first.ScriptSettings.Observability.Enabled == nil || !*first.ScriptSettings.Observability.Enabled || first.ScriptSettings.Observability.HeadSamplingRate == nil || *first.ScriptSettings.Observability.HeadSamplingRate != 0.5 || first.ScriptSettings.Observability.Logs == nil || first.ScriptSettings.Observability.Logs.InvocationLogs == nil || *first.ScriptSettings.Observability.Logs.InvocationLogs {
		t.Fatalf("safe Worker script settings were not read: %+v", first.ScriptSettings)
	}
	encoded, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "hidden-fixture-secret") || strings.Contains(string(encoded), "fixture-token") || strings.Contains(string(encoded), `"settings"`) {
		t.Fatalf("worker response exposed secret or raw settings: %s", encoded)
	}
}

func TestReadWorkerRejectsDuplicateBindingNames(t *testing.T) {
	accountID := strings.Repeat("b", 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/settings") {
			_, _ = w.Write([]byte(`{"success":true,"result":{"bindings":[{"name":"DUP","type":"plain_text","text":"one"},{"name":"DUP","type":"secret_text","text":"two"}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"fixture-worker"}]}`))
	}))
	defer server.Close()
	client := New()
	client.BaseURL = server.URL
	if _, err := client.ReadWorker(context.Background(), "fixture-token", accountID, "fixture-worker"); err == nil {
		t.Fatal("duplicate binding names were accepted")
	}
}

func TestCreateWorkerMultipartContainsOnlyRequestedModuleAndBindings(t *testing.T) {
	accountID := strings.Repeat("c", 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/accounts/"+accountID+"/workers/scripts/fixture-worker" || r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Errorf("unexpected upload request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Header.Get("If-None-Match") != "*" {
			t.Error("creation is missing the non-overwrite condition")
		}
		media, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "multipart/form-data" {
			t.Errorf("unexpected content type: %s", r.Header.Get("Content-Type"))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		reader := multipart.NewReader(r.Body, params["boundary"])
		metadataPart, err := reader.NextPart()
		if err != nil || metadataPart.FormName() != "metadata" {
			t.Errorf("missing metadata part: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var metadata struct {
			MainModule         string              `json:"main_module"`
			CompatibilityDate  string              `json:"compatibility_date"`
			CompatibilityFlags []string            `json:"compatibility_flags"`
			Bindings           []map[string]string `json:"bindings"`
		}
		if err := json.NewDecoder(metadataPart).Decode(&metadata); err != nil {
			t.Errorf("invalid metadata: %v", err)
		}
		modulePart, err := reader.NextPart()
		if err != nil || modulePart.FormName() != "index.js" || modulePart.FileName() != "index.js" {
			t.Errorf("missing module part: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		source, _ := io.ReadAll(modulePart)
		if metadata.MainModule != "index.js" || metadata.CompatibilityDate != "2026-12-01" || len(metadata.CompatibilityFlags) != 1 || metadata.CompatibilityFlags[0] != "nodejs_compat" || len(metadata.Bindings) != 2 {
			t.Errorf("unexpected metadata: %+v", metadata)
			w.WriteHeader(400)
			return
		}
		if metadata.Bindings[0]["name"] != "MODE" || metadata.Bindings[0]["type"] != "plain_text" || metadata.Bindings[0]["text"] != "production" || metadata.Bindings[1]["name"] != "API_KEY" || metadata.Bindings[1]["type"] != "secret_text" || metadata.Bindings[1]["text"] != "fixture-secret" {
			t.Error("ordinary and secret bindings were not included in a single deployment")
		}
		if string(source) != "export default { fetch() { return new Response('ok') } }" {
			t.Errorf("unexpected Worker source: %q", source)
		}
		if _, err := reader.NextPart(); err != io.EOF {
			t.Errorf("unexpected extra multipart part: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"result":{}}`))
	}))
	defer server.Close()
	client := New()
	client.BaseURL = server.URL
	err := client.CreateWorker(context.Background(), "fixture-token", accountID, "fixture-worker", "export default { fetch() { return new Response('ok') } }", "2026-12-01", []string{"nodejs_compat"}, []UploadBinding{{Name: "MODE", Type: "plain_text", Value: "production"}, {Name: "API_KEY", Type: "secret_text", Value: "fixture-secret"}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestValidateWorkerUploadRejectsUnsafeOrAmbiguousInputs(t *testing.T) {
	validSource, validDate := "export default {}", "2026-12-01"
	for _, tc := range []struct {
		name     string
		source   string
		date     string
		flags    []string
		bindings []UploadBinding
	}{
		{name: "bad/name", source: validSource, date: validDate},
		{name: "worker", source: "", date: validDate},
		{name: "worker", source: validSource, date: "2026-02-30"},
		{name: "worker", source: validSource, date: validDate, bindings: []UploadBinding{{Name: "DUP", Type: "plain_text"}, {Name: "DUP", Type: "secret_text"}}},
		{name: "worker", source: validSource, date: validDate, bindings: []UploadBinding{{Name: "unsafe-name", Type: "plain_text"}}},
		{name: "worker", source: validSource, date: validDate, bindings: []UploadBinding{{Name: "UNKNOWN", Type: "json"}}},
		{name: "worker", source: validSource, date: validDate, flags: []string{"bad-flag"}},
	} {
		if err := ValidateWorkerUpload(tc.name, tc.source, tc.date, tc.flags, tc.bindings); err == nil {
			t.Fatalf("unsafe Worker input was accepted: %+v", tc)
		}
	}
}
