package tunnel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"testing"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

func originText(s string) *string { return &s }
func originBool(b bool) *bool     { return &b }

func TestOriginCanonicalInheritanceAndLegacy(t *testing.T) {
	for _, mode := range []string{RoutingSimple, RoutingIngress} {
		r := Routing{ConfigMode: mode, OriginURL: "https://localhost:8080/path?private=secret", OriginRequest: &OriginRequest{HTTPHostHeader: originText("app.example.com:8080"), OriginServerName: originText("origin.example.com"), NoTLSVerify: originBool(true), ConnectTimeout: "1m", TLSTimeout: "10s"}}
		if mode == RoutingIngress {
			r.OriginURL, r.Ingress = "", ingressFixture().Ingress
			r.Ingress.Rules[0].OriginRequest = &OriginRequest{HTTPHostHeader: originText(""), NoTLSVerify: originBool(false), ConnectTimeout: "5s"}
			r.Ingress.Fallback.Service = "https://fallback.example.com"
			r.Ingress.Fallback.OriginRequest = &OriginRequest{OriginServerName: originText("fallback.internal")}
		}
		n, err := normalizeRouting(r)
		if err != nil {
			t.Fatal(err)
		}
		if r.OriginRequest.ConnectTimeout != "1m" || n.OriginRequest.ConnectTimeout != "60s" {
			t.Fatal("normalization changed draft or failed canonical duration")
		}
		data, err := routingYAML(testID, "/tmp/credentials.json", "auto", n)
		if err != nil {
			t.Fatal(err)
		}
		parsed, _, err := runtimeRouting(data, testID, "/tmp/credentials.json")
		if err != nil || !reflect.DeepEqual(parsed.OriginRequest, n.OriginRequest) {
			t.Fatalf("runtime lost advanced settings: %s %v", data, err)
		}
		if mode == RoutingSimple {
			if bytes.Contains(data, []byte(`"originRequest"`)) || !bytes.Contains(data, []byte(`"proxy-connect-timeout": "60s"`)) {
				t.Fatalf("single origin settings not mapped to CLI: %s", data)
			}
		} else {
			o := effectiveOrigin(parsed.OriginRequest, parsed.Ingress.Rules[0].OriginRequest)
			if o.NoTLSVerify == nil || *o.NoTLSVerify || o.HTTPHostHeader == nil || *o.HTTPHostHeader != "" || *o.OriginServerName != "origin.example.com" || o.ConnectTimeout != "5s" || o.TLSTimeout != "10s" {
				t.Fatalf("override inheritance wrong: %+v", o)
			}
		}
		imported, err := importIngressYAML(data, testID)
		if err != nil || !reflect.DeepEqual(imported.Routing, parsed) {
			t.Fatalf("generated YAML import loses settings: %+v %v", imported, err)
		}
		bad := bytes.Replace(data, []byte(`"protocol"`), []byte(`"unknown": true, "protocol"`), 1)
		if _, _, err := runtimeRouting(bad, testID, "/tmp/credentials.json"); err == nil {
			t.Fatal("unknown runtime option accepted")
		}
	}
}

func TestOriginValidationAndYAMLWhitelist(t *testing.T) {
	for _, option := range []*OriginRequest{
		{HTTPHostHeader: originText("app.example.com\r\nAuthorization: secret")}, {HTTPHostHeader: originText("user:pass@example.com")},
		{HTTPHostHeader: originText("localhost:99999")}, {OriginServerName: originText("*.example.com")}, {OriginServerName: originText("https://origin.example.com")},
		{ConnectTimeout: "0s"}, {ConnectTimeout: "301s"}, {ConnectTimeout: "1500ms"}, {TLSTimeout: "garbage"},
	} {
		if _, err := normalizeRouting(Routing{OriginURL: "http://localhost:80", OriginRequest: option}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("invalid settings accepted: %+v %v", option, err)
		}
	}
	for _, yaml := range []string{
		"originRequest: {caPool: /private/key.pem}\nurl: http://localhost:80\n",
		"originRequest: {noTLSVerify: 'false'}\nurl: http://localhost:80\n",
		"originRequest: {connectTimeout: 5}\nurl: http://localhost:80\n",
		"originRequest: {noTLSVerify: false, noTLSVerify: true}\nurl: http://localhost:80\n",
		"originRequest: {httpHostHeader: app.example.com}\nhttp-host-header: other.example.com\nurl: http://localhost:80\n",
	} {
		if _, err := importIngressYAML([]byte(yaml), testID); err == nil {
			t.Fatal("lossy/unsafe import accepted", yaml)
		}
	}
	for _, host := range []string{"localhost", "127.0.0.1", "[::1]:8080", "example.com:443"} {
		if _, err := normalizeRouting(Routing{OriginURL: "http://localhost:80", OriginRequest: &OriginRequest{HTTPHostHeader: &host}}); err != nil {
			t.Fatal(host, err)
		}
	}
}

func TestIngressImportFallbackIndependentOfMappingSize(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rules int
		fixed bool
	}{
		{"http-fallback-with-overrides", 1, false},
		{"fallback-only", 0, false},
		{"two-rules-fixed-fallback", 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Routing{ConfigMode: RoutingIngress, Ingress: &Ingress{Rules: []IngressRule{}, Fallback: IngressService{Service: "https://fallback.internal", OriginRequest: &OriginRequest{HTTPHostHeader: originText("fallback.internal"), NoTLSVerify: originBool(false)}}}}
			if tc.fixed {
				r.Ingress.Fallback = IngressService{Service: "http_status:404"}
			}
			for i := 0; i < tc.rules; i++ {
				r.Ingress.Rules = append(r.Ingress.Rules, IngressRule{ID: "rule-" + strconv.Itoa(i), Hostname: "app" + strconv.Itoa(i) + ".example.com", Service: "http://localhost:80", OriginRequest: &OriginRequest{NoTLSVerify: originBool(false)}})
			}
			data, err := routingYAML(testID, "/tmp/credentials.json", "auto", r)
			if err != nil {
				t.Fatal(err)
			}
			got, err := importIngressYAML(data, testID)
			if err != nil || !reflect.DeepEqual(got.Routing, r) {
				t.Fatalf("import changed rules or fallback: %+v %v", got, err)
			}
		})
	}
}

func TestOriginCreatePatchBackupAndRecovery(t *testing.T) {
	f := newFixture(t)
	upgrades := 0
	f.manager.SetOriginSchemaUpgrade(func() error { upgrades++; return nil })
	input := Input{Name: "fixture", OriginURL: "https://localhost:8080", Protocol: "auto", OriginRequest: &OriginRequest{HTTPHostHeader: originText("app.internal"), NoTLSVerify: originBool(false), ConnectTimeout: "1m"}}
	if task := createFixture(t, f, input); task.State != "succeeded" {
		t.Fatalf("create failed: %+v", task)
	}
	state, _ := readState(f.store, testID)
	if upgrades != 1 || state.OriginRequest.ConnectTimeout != "60s" {
		t.Fatal("advanced creation was not persisted/protected")
	}
	patch := func(p Patch) tasks.Task {
		return workTask(t, f, "tunnel.configure", func(ctx context.Context, run *tasks.Run) (map[string]any, error) {
			return f.manager.Patch(ctx, run, testID, p)
		})
	}
	if task := patch(Patch{Revision: 1, OriginURL: "https://localhost:9090"}); task.State != "succeeded" {
		t.Fatal(task)
	}
	state, _ = readState(f.store, testID)
	if state.OriginRequest == nil || *state.OriginRequest.HTTPHostHeader != "app.internal" {
		t.Fatal("legacy patch erased settings")
	}
	b, _ := json.Marshal(state)
	files, err := f.manager.NormalizeBackup(map[string][]byte{"tunnels/" + testID + "/state.json": b, "tunnels/" + testID + "/credentials.json": credentialFixture()}, "process")
	if err != nil {
		t.Fatal(err)
	}
	var restored State
	if json.Unmarshal(files["tunnels/"+testID+"/state.json"], &restored) != nil || !reflect.DeepEqual(restored.OriginRequest, state.OriginRequest) || !bytes.Contains(files["tunnels/"+testID+"/config.yml"], []byte(`"no-tls-verify": false`)) {
		t.Fatal("backup lost explicit false/advanced origin")
	}
	intent := createIntent{Input: input}
	intent.Input.OriginURL = state.OriginURL
	remote := f.manager.account.Snapshot().Items[0]
	if _, err := f.manager.recoverCreateFiles(intent, remote, credentialFixture()); err != nil {
		t.Fatal("create recovery lost normalized origin", err)
	}
	if task := patch(Patch{Revision: state.Revision, OriginRequest: &OriginRequest{}}); task.State != "succeeded" {
		t.Fatal(task)
	}
	state, _ = readState(f.store, testID)
	if state.OriginRequest != nil {
		t.Fatal("explicit reset did not clear advanced settings")
	}
	if err := ValidateInput(Input{Name: "fixture", OriginURL: "http://localhost:80", Protocol: "auto", OriginRequest: &OriginRequest{ConnectTimeout: "400s"}}); err == nil {
		t.Fatal("invalid advanced creation accepted")
	}
	f.manager.SetOriginSchemaUpgrade(func() error { return config.ErrRevision })
	if task := patch(Patch{Revision: state.Revision, OriginRequest: input.OriginRequest}); task.State != "failed" {
		t.Fatal("schema failure allowed advanced write")
	}
}
