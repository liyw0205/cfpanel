package tunnel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/store"
)

func ingressFixture() Routing {
	return Routing{ConfigMode: RoutingIngress, Ingress: &Ingress{
		Rules: []IngressRule{
			{ID: "api", Hostname: "APP.example.com", Path: "^/api/.*", Service: "http://127.0.0.1:8081"},
			{ID: "web", Hostname: "app.example.com", Service: "http://127.0.0.1:8080"},
			{ID: "wildcard", Hostname: "*.example.net", Service: "https://localhost:9000"},
		}, Fallback: IngressService{Service: "http_status:404"},
	}}
}

func TestHasIngressRoutingFailsClosedOnUnreadableTunnelDirectory(t *testing.T) {
	f := newFixture(t)
	if err := os.RemoveAll(f.store.Path("tunnels")); err != nil {
		t.Fatal(err)
	}
	if f.manager.HasIngressRouting() {
		t.Fatal("missing tunnel directory must not require ingress")
	}
	if err := os.WriteFile(f.store.Path("tunnels"), []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	if !f.manager.HasIngressRouting() {
		t.Fatal("unreadable tunnel directory must preserve ingress capability requirement")
	}
}

func TestIngressRoutingCanonicalAndLegacy(t *testing.T) {
	f := newFixture(t)
	credentials := f.store.Path(filepath.Join("tunnels", testID, "credentials.json"))
	legacy := f.manager.configYAML(testID, "http://localhost:8080", "auto")
	generated, err := routingYAML(testID, credentials, "auto", Routing{OriginURL: "http://localhost:8080"})
	if err != nil || !bytes.Equal(legacy, generated) {
		t.Fatalf("legacy bytes changed: %s, %v", generated, err)
	}
	original := ingressFixture()
	data, err := routingYAML(testID, credentials, "quic", original)
	if err != nil {
		t.Fatal(err)
	}
	if original.Ingress.Rules[0].Hostname != "APP.example.com" {
		t.Fatal("normalization modified caller draft")
	}
	var got runtimeConfiguration
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.URL != "" || len(got.Ingress) != 4 || got.Ingress[0].Hostname != "app.example.com" || got.Ingress[0].Path != "^/api/.*" || got.Ingress[3].Service != "http_status:404" || bytes.Contains(data, []byte(`"id"`)) {
		t.Fatalf("incorrect ingress serialization: %s", data)
	}
	roundtrip, protocol, err := runtimeRouting(data, testID, credentials)
	if err != nil || roundtrip.ConfigMode != RoutingIngress || protocol != "quic" {
		t.Fatalf("runtime roundtrip failed: %+v, %s, %v", roundtrip, protocol, err)
	}
	if _, _, err := runtimeRouting(data, testID, "/wrong/credentials.json"); err == nil {
		t.Fatal("accepted different credentials path")
	}
	if _, _, err := runtimeRouting(append(data, []byte("{}")...), testID, credentials); err == nil {
		t.Fatal("accepted multiple runtime documents")
	}
}

func TestIngressRoutingValidation(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*Routing)
	}{
		{"two authorities", func(r *Routing) { r.OriginURL = "http://localhost:80" }},
		{"unknown mode", func(r *Routing) { r.ConfigMode = "yaml" }},
		{"missing rules", func(r *Routing) { r.Ingress = nil }},
		{"duplicate ID", func(r *Routing) { r.Ingress.Rules[1].ID = "api" }},
		{"duplicate match", func(r *Routing) { r.Ingress.Rules[1].Path = "^/api/.*" }},
		{"unconditional rule", func(r *Routing) { r.Ingress.Rules[0].Hostname, r.Ingress.Rules[0].Path = "", "" }},
		{"invalid wildcard", func(r *Routing) { r.Ingress.Rules[0].Hostname = "api.*.example.com" }},
		{"credentials", func(r *Routing) { r.Ingress.Rules[0].Service = "https://user:secret@example.com" }},
		{"unsupported protocol", func(r *Routing) { r.Ingress.Rules[0].Service = "udp://localhost:22" }},
		{"path limit", func(r *Routing) { r.Ingress.Rules[0].Path = strings.Repeat("a", 2049) }},
		{"missing fallback", func(r *Routing) { r.Ingress.Fallback.Service = "" }},
		{"invalid status", func(r *Routing) { r.Ingress.Fallback.Service = "http_status:999" }},
		{"too many rules", func(r *Routing) { r.Ingress.Rules = make([]IngressRule, MaxIngressRules) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := ingressFixture()
			test.change(&r)
			_, err := normalizeRouting(r)
			var validation *RoutingValidationError
			if !errors.As(err, &validation) || !errors.Is(err, ErrInvalidInput) || len(validation.Issues) == 0 {
				t.Fatalf("invalid draft accepted: %v", err)
			}
		})
	}
	r := ingressFixture()
	r.Ingress.Rules = []IngressRule{{ID: "path-only", Path: "^/health$", Service: "http://localhost:80"}}
	r.Ingress.Fallback.Service = "https://fallback.example.com"
	if _, err := normalizeRouting(r); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeRouting(Routing{ConfigMode: RoutingIngress, Ingress: &Ingress{Rules: []IngressRule{}, Fallback: IngressService{Service: "http_status:404"}}}); err != nil {
		t.Fatal("fallback-only ingress should work", err)
	}
}

func TestIngressImportNoLossOrFileAccess(t *testing.T) {
	data := []byte("tunnel: " + testID + "\ncredentials-file: /does/not/exist/secret.json\nprotocol: http2\ningress:\n  - hostname: APP.example.com\n    path: ^/api/.*\n    service: http://localhost:8081\n  - service: http_status:404\n")
	got, err := importIngressYAML(data, testID)
	if err != nil || got.ConfigMode != RoutingIngress || got.Protocol != "http2" || !got.CredentialsReplaced || len(got.Ingress.Rules) != 1 || got.Ingress.Rules[0].Hostname != "app.example.com" {
		t.Fatalf("import failed: %+v, %v", got, err)
	}
	for _, test := range []string{
		"ingress:\n  - hostname: app.example.com\n    service: http://localhost:80\n",
		"ingress:\n  - service: http_status:404\n    originRequest: {noTLSVerify: true}\n",
		"originRequest: {caPool: /private/ca.pem}\nurl: http://localhost:80\n",
		"url: http://localhost:80\nurl: http://localhost:81\n",
		"ingress:\n  - service: http_status:404\n    service: http_status:403\n",
		"url: http://localhost:80\n---\nurl: http://localhost:81\n",
		"ingress: [ &fallback {service: http_status:404}, *fallback ]\n",
		"tunnel: 99999999-9999-4999-8999-999999999999\nurl: http://localhost:80\n",
		"url: http://localhost:80\ningress: [{service: http_status:404}]\n",
		"ingress: [{service: 404}]\n",
	} {
		if _, err := importIngressYAML([]byte(test), testID); err == nil {
			t.Fatalf("accepted lossy import: %s", test)
		}
	}
	legacy, err := importIngressYAML([]byte("url: http://localhost:80\n"), testID)
	if err != nil || legacy.ConfigMode != RoutingSimple || legacy.Protocol != "auto" {
		t.Fatalf("simple import failed: %+v, %v", legacy, err)
	}
}

func TestIngressOfficialOffline(t *testing.T) {
	binary := os.Getenv("CFPANEL_TEST_INGRESS_BINARY")
	if binary == "" {
		t.Skip("set CFPANEL_TEST_INGRESS_BINARY to run offline validation with an existing binary")
	}
	t.Setenv("PREFIX", "")
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cfg := config.Default()
	cfg.Cloudflared.BinaryMode, cfg.Cloudflared.ExternalPath = "external", binary
	m, err := cloudflared.New(s, func() config.Config { return cfg })
	if err != nil {
		t.Fatal(err)
	}
	home, err := s.Mkdir("offline-home")
	if err != nil {
		t.Fatal(err)
	}
	data, err := routingYAML(testID, s.Path("missing-credentials.json"), "auto", ingressFixture())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Write("offline.yml", data); err != nil {
		t.Fatal(err)
	}
	for i, sample := range []string{"https://app.example.com/api/check", "https://app.example.com/", "https://sub.example.net/", "https://unmatched.example.org/"} {
		match, err := m.ValidateIngress(context.Background(), s.Path("offline.yml"), home, sample)
		if err != nil || match == nil || match.RuleIndex != i {
			t.Fatalf("official match %d: %+v, %v", i, match, err)
		}
	}
	r := ingressFixture()
	r.Ingress.Rules[0].Path = "["
	bad, err := routingYAML(testID, s.Path("missing-credentials.json"), "auto", r)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Write("offline.yml", bad); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ValidateIngress(context.Background(), s.Path("offline.yml"), home, ""); !errors.Is(err, cloudflared.ErrIngressInvalid) {
		t.Fatalf("official invalid regex accepted: %v", err)
	}
	if _, err := os.Stat(s.Path("missing-credentials.json")); !os.IsNotExist(err) {
		t.Fatal("offline checks unexpectedly created credentials")
	}
}
