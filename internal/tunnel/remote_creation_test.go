package tunnel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/tasks"
)

func TestCloudTunnelCreationAndReadOnlyRecovery(t *testing.T) {
	for _, mode := range []string{"success", "token-unavailable", "unknown-configuration"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			var mu sync.Mutex
			created, tokenFail, verificationFail := false, mode == "token-unavailable", false
			creates, writes, tokenReads := 0, 0, 0
			current := json.RawMessage(`{}`)
			version := int64(1)
			base := "/accounts/" + strings.Repeat("a", 32) + "/cfd_tunnel"
			tokenData, _ := json.Marshal(map[string]string{"a": strings.Repeat("a", 32), "s": base64.StdEncoding.EncodeToString(make([]byte, 32)), "t": testID})
			token := base64.StdEncoding.EncodeToString(tokenData)
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Header.Get("Authorization") != "Bearer fixture-secret" {
					t.Error("wrong authorization")
				}
				send := func(value any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": value}) }
				fail := func() { w.WriteHeader(503); _, _ = w.Write([]byte(`{"success":false,"errors":[{"code":1000}]}`)) }
				switch {
				case r.URL.Path == base && r.Method == http.MethodPost:
					var body map[string]any
					_ = json.NewDecoder(r.Body).Decode(&body)
					if body["name"] != "fixture" || body["config_src"] != "cloudflare" || len(body) != 2 {
						t.Error("incorrect cloud create body", body)
					}
					creates++
					created = true
					send(map[string]any{"id": testID, "name": "fixture", "config_src": "cloudflare", "created_at": time.Now().UTC()})
				case r.URL.Path == base+"/"+testID+"/token" && r.Method == http.MethodGet:
					tokenReads++
					if tokenFail {
						fail()
					} else {
						send(token)
					}
				case r.URL.Path == base+"/"+testID+"/configurations":
					if r.Method == http.MethodPut {
						writes++
						var body struct {
							Config json.RawMessage `json:"config"`
						}
						_ = json.NewDecoder(r.Body).Decode(&body)
						current = body.Config
						version++
						if mode == "unknown-configuration" {
							verificationFail = true
							fail()
							return
						}
					}
					if verificationFail {
						fail()
						return
					}
					send(map[string]any{"account_id": strings.Repeat("a", 32), "tunnel_id": testID, "source": "cloudflare", "version": version, "config": current})
				default:
					t.Error("unexpected API", r.Method, r.URL.Path)
					w.WriteHeader(400)
				}
			}))
			defer api.Close()
			f.manager.account.DNSAPIBase = api.URL
			old := f.manager.account.Execute
			f.manager.account.Execute = func(ctx context.Context, path, home string, args []string, log func(string)) ([]byte, error) {
				if !slices.Contains(args, "list") {
					return old(ctx, path, home, args, log)
				}
				mu.Lock()
				defer mu.Unlock()
				if !created {
					return []byte(`[]`), nil
				}
				return json.Marshal([]map[string]any{{"id": testID, "name": "fixture", "config_src": "cloudflare", "created_at": time.Now().UTC(), "connections": []any{}}})
			}
			in := defaultInput()
			in.ConfigSource = "cloudflare"
			task := createFixture(t, f, in)
			if mode == "success" {
				requireSuccess(t, task)
			} else {
				if task.State != "partial" {
					t.Fatal(task)
				}
				mu.Lock()
				tokenFail = false
				verificationFail = false
				mu.Unlock()
				if changed, err := f.manager.RecoverCreations(context.Background(), f.tasks); err != nil || !changed {
					t.Fatal(changed, err)
				}
				task, _ = f.tasks.Get(task.ID)
				requireSuccess(t, task)
			}
			state, err := readState(f.store, testID)
			if err != nil || state.ConfigSource != "cloudflare" || state.ConfigMode != RoutingRemote || f.manager.localConfigState(state) != "valid" {
				t.Fatal(state, err)
			}
			if creates != 1 || writes != 1 || tokenReads < 1 {
				t.Fatal("creation or uncertain PUT was replayed", creates, writes, tokenReads)
			}
			routing, err := cloudRouting(current)
			if err != nil || routing.Ingress.Fallback.Service != in.OriginURL {
				t.Fatal(routing, err)
			}
			data, _ := f.store.Read("tunnels/"+testID+"/config.yml", RoutingLimit)
			if strings.Contains(string(data), "ingress") || strings.Contains(string(data), in.OriginURL) {
				t.Fatal("local routing overrides cloud configuration")
			}
			encoded, _ := json.Marshal(task)
			if strings.Contains(string(encoded), token) || strings.Contains(string(encoded), "TunnelSecret") {
				t.Fatal("task leaked credentials")
			}
		})
	}
}

func TestRemoteLocalSettingsDoNotWriteCloudRouting(t *testing.T) {
	f := newFixture(t)
	requireSuccess(t, createFixture(t, f, defaultInput()))
	state, _ := readState(f.store, testID)
	state.ConfigSource = "cloudflare"
	state.ConfigMode = RoutingRemote
	state.OriginURL = ""
	if err := writeState(f.store, state); err != nil {
		t.Fatal(err)
	}
	patch := func(revision int64, protocol string) tasks.Task {
		return workTask(t, f, "tunnel.local.configure", func(_ context.Context, run *tasks.Run) (map[string]any, error) {
			return f.manager.PatchLocalSettings(run, testID, LocalSettingsPatch{revision, "remote-display", protocol})
		})
	}
	requireSuccess(t, patch(state.Revision, "http2"))
	next, _ := readState(f.store, testID)
	if next.Revision != state.Revision+1 || next.ConfigSource != "cloudflare" || next.ConfigMode != RoutingRemote || next.Protocol != "http2" || next.DisplayName != "remote-display" {
		t.Fatal(next)
	}
	if patch(state.Revision, "quic").State != "failed" {
		t.Fatal("stale revision accepted")
	}
	if patch(next.Revision, "invalid").State != "failed" {
		t.Fatal("invalid protocol accepted")
	}
	data, _ := f.store.Read("tunnels/"+testID+"/config.yml", RoutingLimit)
	if strings.Contains(string(data), "ingress") {
		t.Fatal("remote routing changed")
	}
}
