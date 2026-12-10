package cloudflareapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const contentVersionID = "11111111-1111-4111-8111-111111111111"

func versionModule(name, kind string, content []byte) map[string]any {
	return map[string]any{"name": name, "content_type": kind, "content_base64": base64.StdEncoding.EncodeToString(content)}
}

func versionContentFixture() map[string]any {
	return map[string]any{
		"id": contentVersionID, "number": 3, "created_on": "2026-12-01T12:00:00Z", "main_module": "src/worker.mjs",
		"compatibility_date": "2026-11-01",
		"bindings": []any{
			map[string]any{"name": "AUTH", "type": "secret_text", "text": "fixture-secret-value", "unknown": "fixture-private-value"},
			map[string]any{"name": "KEY", "type": "secret_key", "key_base64": "fixture-secret-key"},
			map[string]any{"name": "MODE", "type": "plain_text", "text": "production"},
		},
		"env":    map[string]any{"AUTH": map[string]any{"type": "secret_text", "text": "fixture-derived-secret"}},
		"assets": map[string]any{"jwt": "fixture-asset-upload-token", "config": map[string]any{"html_handling": "none"}},
		"modules": []any{
			versionModule("src/worker.mjs", "application/javascript+module; charset=utf-8", []byte("export default { fetch() { return new Response('old') } }")),
			versionModule("data/value.bin", "application/octet-stream", []byte{0, 1, 255}),
			versionModule("src/worker.mjs.map", "application/source-map", []byte(`{"version":3,"sources":["worker.ts"],"mappings":""}`)),
		},
	}
}

func versionContentRaw(t *testing.T, result map[string]any) map[string]json.RawMessage {
	t.Helper()
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestReadWorkerVersionContentUsesPinnedVersionAndRedactsMetadata(t *testing.T) {
	account := strings.Repeat("a", 32)
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || r.URL.Path != "/accounts/"+account+"/workers/workers/fixture/versions/"+contentVersionID || r.URL.Query().Get("include") != "modules,sourcemaps" || len(r.URL.Query()) != 1 || r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Errorf("unexpected version request: %s %s", r.Method, r.URL)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": versionContentFixture()})
	}))
	defer upstream.Close()
	client := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
	content, err := client.ReadWorkerVersionContent(context.Background(), "fixture-token", account, "fixture", contentVersionID)
	if err != nil || calls != 1 {
		t.Fatalf("version read failed: calls=%d err=%v", calls, err)
	}
	if content.ID != contentVersionID || content.Number != 3 || content.CreatedAt.IsZero() || content.Bundle.MainModule != "src/worker.mjs" || len(content.Bundle.Modules) != 2 || len(content.SourceMaps) != 1 || !content.HasAssets {
		t.Fatal("version identity or complete content lost")
	}
	if !bytes.Equal(content.Bundle.Modules[1].Content, []byte{0, 1, 255}) || content.SourceMaps[0].Type != "sourcemap" || content.SourceMaps[0].Name != "src/worker.mjs.map" {
		t.Fatal("binary module or source map changed")
	}
	if content.BundleSHA256 != WorkerBundleHash(content.Bundle) || content.BundleSHA256 == content.ArtifactSHA256 {
		t.Fatal("runtime and complete artifact digests were conflated")
	}
	encoded, err := json.Marshal(content)
	if err != nil {
		t.Fatal(err)
	}
	for _, sensitive := range []string{"fixture-secret-value", "fixture-private-value", "fixture-secret-key", "fixture-derived-secret", "fixture-asset-upload-token"} {
		if bytes.Contains(encoded, []byte(sensitive)) || bytes.Contains(content.Metadata, []byte(sensitive)) {
			t.Fatalf("version metadata exposed %s", sensitive)
		}
	}
	if bytes.Contains(encoded, []byte(`"metadata"`)) || bytes.Contains(content.Metadata, []byte(`"env"`)) || bytes.Contains(content.Metadata, []byte(`"modules"`)) || !bytes.Contains(content.Metadata, []byte(`"html_handling":"none"`)) || !bytes.Contains(content.Metadata, []byte(`"text":"production"`)) {
		t.Fatal("private metadata was exposed or ordinary configuration lost")
	}
	var settings map[string]json.RawMessage
	_ = json.Unmarshal(content.Metadata, &settings)
	bindings, err := workerRawBindings(settings["bindings"])
	if err != nil || string(bindings["AUTH"]) != `{"name":"AUTH","type":"secret_text"}` || string(bindings["KEY"]) != `{"name":"KEY","type":"secret_key"}` {
		t.Fatal("secret binding identity was not preserved independently of its value")
	}
}

func TestWorkerVersionContentRejectsIncompleteIdentityAndModules(t *testing.T) {
	cases := map[string]func(map[string]any){
		"missing id":        func(v map[string]any) { delete(v, "id") },
		"different id":      func(v map[string]any) { v["id"] = "22222222-2222-4222-8222-222222222222" },
		"latest alias":      func(v map[string]any) { v["id"] = "latest" },
		"missing timestamp": func(v map[string]any) { delete(v, "created_on") },
		"invalid timestamp": func(v map[string]any) { v["created_on"] = "unknown" },
		"missing number":    func(v map[string]any) { delete(v, "number") },
		"invalid date":      func(v map[string]any) { v["compatibility_date"] = "2026-02-30" },
		"missing entry":     func(v map[string]any) { delete(v, "main_module") },
		"missing modules":   func(v map[string]any) { delete(v, "modules") },
		"null modules":      func(v map[string]any) { v["modules"] = nil },
		"missing bindings":  func(v map[string]any) { delete(v, "bindings") },
		"duplicate binding": func(v map[string]any) { v["bindings"] = append(v["bindings"].([]any), v["bindings"].([]any)[0]) },
		"invalid assets":    func(v map[string]any) { v["assets"] = []any{} },
		"unknown module": func(v map[string]any) {
			v["modules"].([]any)[1].(map[string]any)["content_type"] = "application/x-unknown"
		},
		"missing content": func(v map[string]any) { delete(v["modules"].([]any)[0].(map[string]any), "content_base64") },
		"null content":    func(v map[string]any) { v["modules"].([]any)[0].(map[string]any)["content_base64"] = nil },
		"invalid base64":  func(v map[string]any) { v["modules"].([]any)[0].(map[string]any)["content_base64"] = "@@@" },
		"invalid text": func(v map[string]any) {
			v["modules"].([]any)[0] = versionModule("src/worker.mjs", "application/javascript+module", []byte{255})
		},
		"empty entry":        func(v map[string]any) { v["modules"].([]any)[0].(map[string]any)["content_base64"] = "" },
		"duplicate filename": func(v map[string]any) { v["modules"].([]any)[2].(map[string]any)["name"] = "src/worker.mjs" },
		"parent conflict":    func(v map[string]any) { v["modules"].([]any)[2].(map[string]any)["name"] = "src/worker.mjs/child.map" },
		"unsafe path":        func(v map[string]any) { v["modules"].([]any)[1].(map[string]any)["name"] = "../data.bin" },
		"invalid source map": func(v map[string]any) {
			v["modules"].([]any)[2] = versionModule("src/worker.mjs.map", "application/source-map", []byte(`[]`))
		},
		"invalid source map text": func(v map[string]any) {
			v["modules"].([]any)[2] = versionModule("src/worker.mjs.map", "application/source-map", []byte{'{', '"', 255, '"', ':', '0', '}'})
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			fixture := versionContentFixture()
			change(fixture)
			if _, err := readWorkerVersionContent(versionContentRaw(t, fixture), contentVersionID); !errors.Is(err, ErrWorkerVersionContent) {
				t.Fatalf("incomplete content accepted or non-redacted error returned: %v", err)
			}
		})
	}
	fixture := versionContentFixture()
	fixture["modules"].([]any)[1] = versionModule("data/empty.txt", "text/plain", []byte{})
	delete(fixture, "assets")
	content, err := readWorkerVersionContent(versionContentRaw(t, fixture), contentVersionID)
	if err != nil || content.HasAssets || len(content.Bundle.Modules[1].Content) != 0 {
		t.Fatal("empty ordinary module or absent assets rejected", err)
	}
	fixture["modules"] = []any{fixture["modules"].([]any)[0]}
	content, err = readWorkerVersionContent(versionContentRaw(t, fixture), contentVersionID)
	if err != nil || content.SourceMaps == nil || len(content.SourceMaps) != 0 || content.ArtifactSHA256 != content.BundleSHA256 {
		t.Fatal("version without source maps was not represented precisely", err)
	}
}

func TestReadWorkerVersionContentRejectsAliasesBeforeRequests(t *testing.T) {
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer upstream.Close()
	client := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
	for _, input := range [][3]string{
		{strings.Repeat("a", 32), "fixture", "latest"},
		{strings.Repeat("a", 32), "fixture", "11111111"},
		{strings.Repeat("a", 32), "fixture", "../other"},
		{"invalid", "fixture", contentVersionID},
		{strings.Repeat("a", 32), "../other", contentVersionID},
	} {
		if _, err := client.ReadWorkerVersionContent(context.Background(), "fixture", input[0], input[1], input[2]); !errors.Is(err, ErrWorkerVersionContent) {
			t.Fatalf("invalid version address accepted: %v", err)
		}
	}
	if calls != 0 {
		t.Fatal("invalid identity made an upstream request")
	}
}

func TestReadWorkerVersionContentNeverFallsBackOnUpstreamFailure(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests, http.StatusInternalServerError} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"fixture-secret-upstream"}]}`))
			}))
			defer upstream.Close()
			client := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
			_, err := client.ReadWorkerVersionContent(context.Background(), "fixture", strings.Repeat("a", 32), "fixture", contentVersionID)
			var apiErr *Error
			if !errors.As(err, &apiErr) || apiErr.Status != status || calls != 1 || strings.Contains(err.Error(), "fixture-secret-upstream") {
				t.Fatal("upstream failure retried, hidden or exposed", calls, err)
			}
		})
	}
}

func TestClientScopedResponseLimitPreservesDefaultAndNeverRetries(t *testing.T) {
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]string{"value": strings.Repeat("a", 1000)}})
	}))
	defer upstream.Close()
	client := &Client{HTTP: upstream.Client(), BaseURL: upstream.URL}
	var value map[string]string
	if _, err := client.doWithResponseLimit(context.Background(), "fixture", http.MethodGet, "/fixture", "application/json", nil, nil, &value, 2048); err != nil || len(value["value"]) != 1000 || calls != 1 {
		t.Fatal("scoped read failed", err)
	}
	if _, err := client.doWithResponseLimit(context.Background(), "fixture", http.MethodGet, "/fixture", "application/json", nil, nil, &value, 256); err == nil || calls != 2 {
		t.Fatal("oversized response accepted or retried", err)
	}
	if _, err := client.JSON(context.Background(), "fixture", http.MethodGet, "/fixture", nil, &value); err != nil || calls != 3 {
		t.Fatal("scoped read changed the default response limit", err)
	}
	if _, err := client.doWithResponseLimit(context.Background(), "fixture", http.MethodGet, "/fixture", "application/json", nil, nil, &value, 0); err == nil || calls != 3 {
		t.Fatal("invalid response limit made a request", err)
	}
	if responseLimit != 16<<20 || workerVersionResponseLimit <= responseLimit {
		t.Fatal("version limit no longer accounts for base64 overhead independently")
	}
}
