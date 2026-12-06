package cloudflared

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/store"
)

func ingressManagerFixture(t *testing.T) (*store.Store, *Manager) {
	t.Helper()
	t.Setenv("PREFIX", "")
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	m, err := New(s, config.Default)
	if err != nil {
		t.Fatal(err)
	}
	return s, m
}

func TestIngressCommandsAndResult(t *testing.T) {
	s, m := ingressManagerFixture(t)
	m.Inspect = func(context.Context, string) (string, Capabilities, error) {
		return "2026.12.0", Capabilities{Ingress: true}, nil
	}
	if err := s.Write("bin/"+managedName(), []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	home, err := s.Mkdir("isolated-home")
	if err != nil {
		t.Fatal(err)
	}
	configPath := s.Path("config with spaces.yml")
	var calls [][]string
	m.Execute = func(_ context.Context, binary, gotHome string, args []string, _ func(string)) ([]byte, error) {
		if binary != m.Binary() || gotHome != home || slices.Contains(args, "--origincert") || slices.Contains(args, "login") {
			t.Fatal("unexpected credentials or environment")
		}
		calls = append(calls, slices.Clone(args))
		if slices.Contains(args, "rule") {
			return []byte("Using rules from config\nMatched rule #2\nhostname: *.example.net\nservice: http://localhost:80\n"), nil
		}
		return nil, nil
	}
	match, err := m.ValidateIngress(context.Background(), configPath, home, "https://sub.example.net/?value=x;y")
	if err != nil || match == nil || match.RuleIndex != 2 || len(calls) != 2 {
		t.Fatalf("validation failed: %+v, %v, %v", match, err, calls)
	}
	if !slices.Equal(calls[0], []string{"--no-autoupdate", "tunnel", "--config", configPath, "ingress", "validate"}) || calls[1][len(calls[1])-1] != "https://sub.example.net/?value=x;y" {
		t.Fatal("unsafe or incorrect argument order")
	}
	for _, sample := range []string{"file:///etc/passwd", "https://user:secret@example.com/", "https://example.com/\n--help"} {
		before := len(calls)
		if _, err := m.ValidateIngress(context.Background(), configPath, home, sample); !errors.Is(err, ErrIngressInvalid) || len(calls) != before {
			t.Fatalf("bad sample reached CLI: %q, %v", sample, err)
		}
	}
	if _, err := m.ValidateIngress(context.Background(), filepath.Base(configPath), home, ""); err == nil {
		t.Fatal("relative config accepted")
	}
	m.Execute = func(context.Context, string, string, []string, func(string)) ([]byte, error) {
		return nil, errors.New("private credential path must not leak")
	}
	if _, err := m.ValidateIngress(context.Background(), configPath, home, ""); err != ErrIngressInvalid {
		t.Fatal("CLI error was not sanitized", err)
	}
}

func TestIngressMissingCapabilityAndMalformedMatch(t *testing.T) {
	s, m := ingressManagerFixture(t)
	if err := s.Write("bin/"+managedName(), []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	m.Inspect = func(context.Context, string) (string, Capabilities, error) { return "2026.12.0", Capabilities{}, nil }
	if _, err := m.ValidateIngress(context.Background(), s.Path("config.yml"), s.Dir, ""); err != ErrIngressUnavailable {
		t.Fatal("missing capability accepted", err)
	}
	m.Inspect = func(context.Context, string) (string, Capabilities, error) {
		return "2026.12.0", Capabilities{Ingress: true}, nil
	}
	m.Invalidate()
	for _, output := range []string{"", "Matched rule #64\n", "Matched rule #1\nMatched rule #2\n", "Matched rule #1 trailing text\n"} {
		m.Execute = func(_ context.Context, _, _ string, args []string, _ func(string)) ([]byte, error) {
			if slices.Contains(args, "rule") {
				return []byte(output), nil
			}
			return nil, nil
		}
		if _, err := m.ValidateIngress(context.Background(), s.Path("config.yml"), s.Dir, "https://example.com/"); err != ErrIngressInvalid {
			t.Fatalf("malformed match accepted: %q, %v", output, err)
		}
	}
}
