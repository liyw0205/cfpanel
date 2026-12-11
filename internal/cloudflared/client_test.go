package cloudflared

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"
)

func TestExecuteHelper(t *testing.T) {
	if !slices.Contains(os.Args, "cfpanel-command-fixture") {
		return
	}
	if slices.Contains(os.Args, "fail") {
		fmt.Fprintln(os.Stdout, "stdout fixture")
		fmt.Fprintln(os.Stderr, "API error [10000]: Authentication error; Authorization: Bearer fixture-private-token")
		os.Exit(1)
	}
	if slices.Contains(os.Args, "sleep") {
		time.Sleep(time.Second)
	}
	if slices.Contains(os.Args, "large") {
		b := make([]byte, 2<<20)
		os.Stdout.Write(b)
		os.Exit(0)
	}
	fmt.Fprintln(os.Stderr, "fixture diagnostic, not JSON")
	json.NewEncoder(os.Stdout).Encode(map[string]string{"home": os.Getenv("HOME"), "token": os.Getenv("TUNNEL_TOKEN"), "cert": os.Getenv("TUNNEL_ORIGIN_CERT")})
	os.Exit(0)
}

func TestExecuteSeparatesOutputAndEnvironment(t *testing.T) {
	t.Setenv("TUNNEL_TOKEN", "must-not-leak")
	t.Setenv("TUNNEL_ORIGIN_CERT", "must-not-leak")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	b, err := Execute(context.Background(), binary, home, []string{"-test.run=TestExecuteHelper", "--", "cfpanel-command-fixture"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]string
	if err := json.Unmarshal(b, &result); err != nil {
		t.Fatalf("stderr contaminated JSON: %q", b)
	}
	if result["home"] != home || result["token"] != "" || result["cert"] != "" {
		t.Fatal("unnecessary credentials inherited")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := Execute(ctx, binary, home, []string{"-test.run=TestExecuteHelper", "--", "cfpanel-command-fixture", "sleep"}, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout lost: %v", err)
	}
	if _, err := Execute(context.Background(), binary, home, []string{"-test.run=TestExecuteHelper", "--", "cfpanel-command-fixture", "large"}, nil); !errors.Is(err, ErrCommand) {
		t.Fatalf("oversized output accepted: %v", err)
	}
	if _, err := command(context.Background(), binary, "-test.run=TestExecuteHelper", "--", "cfpanel-command-fixture", "large"); err == nil {
		t.Fatal("inspection output limit bypassed")
	}
}
