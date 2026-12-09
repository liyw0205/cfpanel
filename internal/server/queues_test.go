package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

func TestQueuesUseProviderCredentialsAndReadsRemainTaskFree(t *testing.T) {
	a, s, cookie, csrf := testServer(t)
	account, id, token, calls := strings.Repeat("a", 32), strings.Repeat("b", 32), "global-queues-fixture", 0
	if err := a.Accounts.SetIdentity("legacy", account); err != nil {
		t.Fatal(err)
	}
	credential := cloudflareapi.TokenCredential{Schema: 1, AccountID: account, Token: token, Revision: 1, VerifiedService: "workers", CheckedAt: time.Now().UTC()}
	if err := a.Store.WriteJSON(cloudflareapi.GlobalTokenPath, credential); err != nil {
		t.Fatal(err)
	}
	mode := "complete"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "GET" || !strings.HasPrefix(r.URL.Path, "/accounts/"+account+"/queues") || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("wrong scope/token or mutation")
		}
		if mode == "denied" {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"never-forward"}]}`))
			return
		}
		if mode == "drift" {
			next := credential
			next.Token, next.Revision = "changed-queues-fixture", 2
			if err := a.Store.WriteJSON(cloudflareapi.GlobalTokenPath, next); err != nil {
				t.Error(err)
			}
		}
		item := map[string]any{"queue_id": id, "queue_name": "jobs", "settings": map[string]any{"delivery_delay": 0, "delivery_paused": false}}
		var result any = []any{item}
		if strings.HasSuffix(r.URL.Path, "/"+id) {
			result = item
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result})
	}))
	defer upstream.Close()
	a.Apps.Client.BaseURL = upstream.URL
	base := "/api/apps/accounts/legacy/queues"
	if response := call(s, "GET", base, "", nil, "", ""); response.Code != 401 || calls != 0 {
		t.Fatal("anonymous access allowed")
	}
	for _, path := range []string{base + "?provider=dns", base + "/invalid", base + "/" + id + "/messages", "/api/apps/accounts/missing/queues"} {
		if response := call(s, "GET", path, "", cookie, csrf, ""); response.Code < 400 || calls != 0 {
			t.Fatal("invalid request reached upstream", path, response.Code)
		}
	}
	for _, method := range []string{"POST", "PUT", "DELETE"} {
		if response := call(s, method, base, "{}", cookie, csrf, "http://panel.test"); (method == "POST" && response.Code != 400 || method != "POST" && response.Code != 404) || calls != 0 {
			t.Fatal("read-only endpoint accepted mutation")
		}
	}
	for _, path := range []string{base, base + "/" + id} {
		response := call(s, "GET", path, "", cookie, csrf, "")
		if response.Code != 200 || !strings.Contains(response.Body.String(), "jobs") || strings.Contains(response.Body.String(), token) {
			t.Fatal("global read failed", response.Code, response.Body)
		}
	}
	for _, provider := range []string{"workers", "pages"} {
		token = provider + "-queues-fixture"
		override := credential
		override.Token, override.VerifiedService = token, provider
		if err := a.Store.WriteJSON("cloudflare/"+provider+"-token.json", override); err != nil {
			t.Fatal(err)
		}
		if response := call(s, "GET", base+"?provider="+provider, "", cookie, csrf, ""); response.Code != 200 {
			t.Fatal("provider override failed", response.Code, response.Body)
		}
		inactive := false
		override.Schema, override.Enabled = 2, &inactive
		if err := a.Store.WriteJSON("cloudflare/"+provider+"-token.json", override); err != nil {
			t.Fatal(err)
		}
	}
	token = credential.Token
	before, _ := a.Store.Read(cloudflareapi.GlobalTokenPath, 64<<10)
	mode = "denied"
	if response := call(s, "GET", base, "", cookie, csrf, ""); response.Code != 403 || strings.Contains(response.Body.String(), "never-forward") {
		t.Fatal("denied read leaked or succeeded", response.Code, response.Body)
	}
	after, _ := a.Store.Read(cloudflareapi.GlobalTokenPath, 64<<10)
	if !bytes.Equal(before, after) {
		t.Fatal("failed read changed Token")
	}
	mode = "drift"
	if response := call(s, "GET", base, "", cookie, csrf, ""); response.Code != 409 || strings.Contains(response.Body.String(), "jobs") {
		t.Fatal("old credential result accepted after drift", response.Code, response.Body)
	}
	if len(a.Tasks.List()) != 0 {
		t.Fatal("read created mutation tasks")
	}
}
