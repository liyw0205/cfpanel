package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/store"
)

func TestOfflineConfigRefusesRuntimeSwitchWithManagedTunnels(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(s); err != nil {
		t.Fatal(err)
	}
	state := struct {
		Ownership string `json:"ownership"`
	}{Ownership: "managed"}
	data, _ := json.Marshal(state)
	if err := s.Write(filepath.Join("tunnels", "11111111-2222-4333-8444-555555555555", "state.json"), data); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	if err := configCommand(dir, []string{"set", "runtime.mode", "systemd"}); err == nil || !strings.Contains(err.Error(), "managed tunnels exist") {
		t.Fatalf("runtime mode change was accepted: %v", err)
	}
	if err := configCommand(dir, []string{"set", "runtime.systemdScope", "system"}); err == nil || !strings.Contains(err.Error(), "managed tunnels exist") {
		t.Fatalf("systemd scope change was accepted: %v", err)
	}
	s, err = store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cfg, err := config.Load(s)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Runtime.Mode != "process" || cfg.Runtime.SystemdScope != "user" || cfg.Revision != 1 {
		t.Fatalf("refused change mutated config: %+v", cfg.Runtime)
	}
}

func TestOfflineConfigFailsClosedOnUnreadableTunnelState(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(s); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Mkdir(filepath.Join("tunnels", "broken")); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := configCommand(dir, []string{"set", "runtime.mode", "systemd"}); err == nil || !strings.Contains(err.Error(), "cannot verify local tunnels") {
		t.Fatalf("unreadable tunnel state did not fail closed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.json")); err != nil {
		t.Fatal(err)
	}
}
