package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/service"
	"github.com/liyw0205/cfpanel/internal/store"
)

func TestRunningMessageSeparatesListenAndControlAddress(t *testing.T) {
	for _, test := range []struct {
		listen, want string
	}{
		{"0.0.0.0:19119", "CFPanel running, listening on 0.0.0.0:19119"},
		{"192.0.2.10:20119", "CFPanel running, listening on 192.0.2.10:20119"},
		{"", "CFPanel running (local control: http://127.0.0.1:19119)"},
	} {
		got := runningMessage(service.Instance{Address: "127.0.0.1:19119", ListenAddress: test.listen})
		if got != test.want {
			t.Fatalf("listen %q: got %q, want %q", test.listen, got, test.want)
		}
	}
}

func TestSourceVersionMatchesProject(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "VERSION"))
	if err != nil || strings.TrimSpace(string(data)) != version {
		t.Fatalf("source version %q disagrees with VERSION %q: %v", version, data, err)
	}
}

func TestCommandHelpAndUnexpectedArgumentsBeforeDataAccess(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "not-created")
	for _, args := range [][]string{{"--help"}, {"-h"}, {"status", "--help"}, {"start", "--help"}, {"stop", "-h"}, {"restart", "--help"}, {"serve", "-h"}, {"config", "show", "--help"}, {"service", "install", "--help"}, {"auth", "reset", "--help"}, {"update-backups", "archive", "-h"}} {
		if err := run(append([]string{"--data-dir", dir}, args...)); err != nil {
			t.Fatal("subcommand help attempted execution", args, err)
		}
	}
	for _, command := range []string{"version", "serve", "start", "stop", "restart", "status", "help", "config", "auth", "service", "update-backups"} {
		if err := run([]string{"--data-dir", dir, command, "unexpected"}); err == nil {
			t.Fatal("unexpected command argument ignored", command)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("argument handling touched the data directory", err)
	}
}

func TestCommandShapePreservesValidArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"serve"}, {"start"}, {"stop"}, {"restart"}, {"status"}, {"config", "show"}, {"config", "example"}, {"config", "set", "server.port", "19119"}, {"service", "status"}, {"auth", "reset"}, {"update-backups", "archive"}} {
		got, err := commandArgs(args)
		if err != nil || len(got) == 0 || len(args) != 0 && strings.Join(got, "|") != strings.Join(args, "|") {
			t.Fatal("valid command changed", args, got, err)
		}
	}
}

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
