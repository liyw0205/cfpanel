package cloudflared

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func credentialsFixture() []byte {
	b, _ := json.Marshal(TunnelCredentials{AccountTag: strings.Repeat("a", 32), TunnelID: fixtureID, TunnelSecret: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	return b
}

func TestTunnelCredentialsValidateActualSecretAndIdentity(t *testing.T) {
	if _, err := ParseTunnelCredentials(credentialsFixture(), fixtureID); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"AccountTag", "TunnelSecret", "TunnelID", "Endpoint", "unknown"} {
		var c map[string]string
		_ = json.Unmarshal(credentialsFixture(), &c)
		c[field] = "invalid"
		b, _ := json.Marshal(c)
		if _, err := ParseTunnelCredentials(b, fixtureID); err == nil {
			t.Fatalf("invalid %s accepted", field)
		}
	}
	if _, err := ParseTunnelCredentials(credentialsFixture(), "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"); err == nil {
		t.Fatal("wrong tunnel credential accepted")
	}
	var c TunnelCredentials
	_ = json.Unmarshal(credentialsFixture(), &c)
	c.TunnelSecret = base64.StdEncoding.EncodeToString(make([]byte, 31))
	b, _ := json.Marshal(c)
	if _, err := ParseTunnelCredentials(b, fixtureID); err == nil {
		t.Fatal("short decoded secret accepted")
	}
}

func TestRemoteJSONFieldNamesAndPendingConnections(t *testing.T) {
	items, err := parseRemote([]byte(`[{"id":"` + fixtureID + `","name":"fixture","created_at":"2026-11-23T13:10:20Z","deleted_at":"0001-01-01T00:00:00Z","connections":[{"is_pending_reconnect":true},{"is_pending_reconnect":false}]}]`))
	if err != nil || len(items) != 1 || items[0].CreatedAt.IsZero() || items[0].Connections != 1 {
		t.Fatalf("official fields not handled: %#v %v", items, err)
	}
}
