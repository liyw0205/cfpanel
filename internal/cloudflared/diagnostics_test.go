package cloudflared

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCommandDiagnosticsAreBoundedAndRedacted(t *testing.T) {
	cert, err := NewTokenOriginCert(strings.Repeat("a", 32), strings.Repeat("b", 32), "short-secret")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "cert.pem")
	if err := os.WriteFile(path, cert, 0600); err != nil {
		t.Fatal(err)
	}
	raw := "API error [10000]: Authentication error\nBare credential: short-secret\nAuthorization: Bearer hidden-header-value\n" +
		`{"apiToken":"hidden-json-value","TunnelSecret":"hidden-tunnel-value"}` + "\n" +
		"https://dash.cloudflare.com/argotunnel?callback=private-callback\n" + string(cert) + "\n" +
		strings.Repeat("cfut_abcd", 8) + "\n" + strings.Repeat("诊断 ", 2000)
	err = commandFailure(raw, []string{"--origincert", path})
	var failure *CommandError
	if !errors.Is(err, ErrCommand) || !errors.As(err, &failure) || failure.Reason != "permission" || len(failure.Diagnostic) > diagnosticLimit || !utf8.ValidString(failure.Diagnostic) {
		t.Fatalf("invalid diagnostic: %+v", failure)
	}
	for _, secret := range []string{"short-secret", "hidden-header-value", "hidden-json-value", "hidden-tunnel-value", "private-callback", "BEGIN ARGO", "cfut_abcd"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("secret %q leaked", secret)
		}
	}
	if !strings.Contains(failure.Diagnostic, "[10000]") || !strings.Contains(failure.Diagnostic, "[truncated]") {
		t.Fatal("useful diagnostic or truncation marker missing")
	}
}

func TestCommandDiagnosticsCategories(t *testing.T) {
	for _, tc := range []struct{ raw, reason string }{
		{"HTTP 429: Too many requests", "rate_limit"},
		{"DNS record already exists", "conflict"},
		{"HTTP 403: Forbidden", "permission"},
		{"dial tcp: no such host", "network"},
		{"unexpected cloudflared failure", "command"},
		{"", "command"},
	} {
		failure := commandFailure(tc.raw, nil).(*CommandError)
		if failure.Reason != tc.reason {
			t.Fatalf("%q: %s, want %s", tc.raw, failure.Reason, tc.reason)
		}
	}
	if got := sanitizeDiagnostic("\x1b[31merror\x1b[0m\x00\r\nBearer header-value\npassword='two words'", nil); got != "error\nBearer [redacted]\npassword=[redacted]" {
		t.Fatalf("unsafe control characters/credentials retained: %q", got)
	}
}

func TestCommandDiagnosticsNormalizeBeforeRedaction(t *testing.T) {
	raw := "token\x1b[31m=\x1b[0mfield-value\nBare credential: short-\x1b[31msecret\x1b[0m\nAuthorization\x00: Bearer header-value"
	got := sanitizeDiagnostic(raw, []string{"short-secret"})
	if got != "token=[redacted]\nBare credential: [redacted]\nAuthorization: [redacted]" {
		t.Fatalf("formatting bypassed redaction: %q", got)
	}
}

func TestExecutePreservesFailedStderrWithoutMixingStdout(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := Execute(context.Background(), binary, t.TempDir(), []string{"-test.run=TestExecuteHelper", "--", "cfpanel-command-fixture", "fail"}, nil)
	var failure *CommandError
	if data != nil || !errors.Is(err, ErrCommand) || !errors.As(err, &failure) || failure.Reason != "permission" || !strings.Contains(failure.Diagnostic, "[10000]") || strings.Contains(failure.Diagnostic, "stdout fixture") || strings.Contains(failure.Diagnostic, "fixture-private-token") {
		t.Fatalf("failed stderr was lost or exposed secrets: %v", err)
	}
}
