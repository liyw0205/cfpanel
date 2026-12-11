package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/liyw0205/cfpanel/internal/app"
	"github.com/liyw0205/cfpanel/internal/auth"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/panelupdate"
	"github.com/liyw0205/cfpanel/internal/server"
	"github.com/liyw0205/cfpanel/internal/service"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/web"
)

var version = "v0.78.0"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(args []string) error {
	if len(args) == 1 && args[0] == "__web-manifest" {
		manifest, err := web.BuildAssetManifest(web.Assets(), version)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(manifest)
	}
	if len(args) == 2 && args[0] == "__update-helper" {
		dir := os.Getenv("CFPANEL_UPDATE_DIR")
		if dir == "" {
			return errors.New("update helper requires a local data directory")
		}
		return panelupdate.RunHelper(dir, args[1])
	}
	if len(args) == 2 && args[0] == "__update-rollback" {
		dir := os.Getenv("CFPANEL_UPDATE_DIR")
		if dir == "" {
			return errors.New("rollback helper requires a local data directory")
		}
		return panelupdate.RunRollbackHelper(dir, args[1])
	}
	f := flag.NewFlagSet("cfpanel", flag.ContinueOnError)
	dir := f.String("data-dir", "", "private runtime data directory (environment default)")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	rest, err := commandArgs(f.Args())
	if err != nil {
		return err
	}
	if rest[0] == "version" {
		fmt.Println(version)
		return nil
	}
	if rest[0] == "help" {
		defaultDir, _ := config.DefaultDataDir()
		fmt.Println("CFPanel " + version + "\n\nUsage: cfpanel [--data-dir PATH] <command>\n  serve                    foreground Web service\n  start|stop|restart        background service control\n  status                   service status\n  service install|uninstall|status  Linux panel systemd registration\n  config show|example      configuration\n  config set KEY VALUE     persist a configuration field\n  auth reset               reset administrator Token locally\n  update-backups archive   archive old update backups (panel stopped)\n  version                  version\n\nDefault: 0.0.0.0:19119, data: " + defaultDir)
		return nil
	}
	absolute, legacy, err := config.ResolveDataDir(*dir)
	if err != nil {
		return err
	}
	if legacy {
		fmt.Fprintln(os.Stderr, "Using existing legacy data directory: "+absolute+"; stop and back up before relocating it.")
	}
	switch rest[0] {
	case "update-backups":
		if len(rest) != 2 || rest[1] != "archive" {
			return errors.New("usage: update-backups archive (stop the panel first)")
		}
		count, err := panelupdate.ArchiveUpdateBackups(absolute)
		if err == nil {
			fmt.Printf("Archived %d old update data backups locally in %s\n", count, filepath.Join(absolute, "updates", "cfpanel", "archive"))
		}
		return err
	case "serve":
		return serve(absolute)
	case "service":
		if len(rest) != 2 {
			return errors.New("usage: service install|uninstall|status")
		}
		m := service.NewPanelSystemd(absolute)
		switch rest[1] {
		case "install":
			executable, err := os.Executable()
			if err != nil {
				return err
			}
			return m.Register(context.Background(), executable)
		case "uninstall":
			return m.Unregister(context.Background())
		case "status":
			return printJSON(m.Status(context.Background()))
		default:
			return errors.New("usage: service install|uninstall|status")
		}
	case "start":
		c, err := service.Start(absolute)
		if err != nil {
			return err
		}
		fmt.Println(runningMessage(c.Instance))
		return nil
	case "stop":
		return service.Stop(absolute)
	case "restart":
		if _, err := service.Connect(absolute); err == nil {
			if err := service.Stop(absolute); err != nil {
				return err
			}
		}
		c, err := service.Start(absolute)
		if err != nil {
			return err
		}
		fmt.Println(runningMessage(c.Instance))
		return nil
	case "status":
		c, err := service.Connect(absolute)
		if err != nil {
			return err
		}
		b, err := c.Request("GET", "/api/status", nil)
		if err == nil {
			fmt.Print(string(b))
		}
		return err
	case "config":
		return configCommand(absolute, rest[1:])
	case "auth":
		return authCommand(absolute, rest[1:])
	default:
		return errors.New("unknown command; use cfpanel help")
	}
}

func commandArgs(args []string) ([]string, error) {
	if len(args) == 0 {
		return []string{"serve"}, nil
	}
	if len(args) >= 2 && (args[len(args)-1] == "--help" || args[len(args)-1] == "-h") {
		if len(args) == 2 || len(args) == 3 && (args[0] == "config" || args[0] == "service" || args[0] == "auth" || args[0] == "update-backups") {
			return []string{"help"}, nil
		}
	}
	valid := false
	switch args[0] {
	case "serve", "start", "stop", "restart", "status", "version", "help":
		valid = len(args) == 1
	case "service":
		valid = len(args) == 2 && (args[1] == "install" || args[1] == "uninstall" || args[1] == "status")
	case "auth":
		valid = len(args) == 2 && args[1] == "reset"
	case "update-backups":
		valid = len(args) == 2 && args[1] == "archive"
	case "config":
		valid = len(args) == 2 && (args[1] == "show" || args[1] == "example") || len(args) == 4 && args[1] == "set"
	}
	if !valid {
		return nil, errors.New("invalid command arguments; use cfpanel help")
	}
	return args, nil
}

func runningMessage(instance service.Instance) string {
	if instance.ListenAddress != "" {
		return "CFPanel running, listening on " + instance.ListenAddress
	}
	return "CFPanel running (local control: http://" + instance.Address + ")"
}

func serve(dir string) (err error) {
	a, err := app.Open(dir, version)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil && !errors.Is(err, panelupdate.ErrRollbackScheduled) {
			if recoveryErr := panelupdate.FailedStartup(a.Store, version, err); recoveryErr != nil {
				err = errors.Join(err, recoveryErr)
			}
		}
		_ = a.Close()
	}()
	monitorCtx, stopMonitoring := context.WithCancel(context.Background())
	monitorDone := make(chan struct{})
	go func() { defer close(monitorDone); a.Tunnels.Monitor(monitorCtx) }()
	defer func() { stopMonitoring(); <-monitorDone }()
	cfg := a.Config()
	listener, err := net.Listen("tcp", cfg.Server.Address())
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.Server.Address(), err)
	}
	defer listener.Close()
	loop := "127.0.0.1"
	bind := net.ParseIP(cfg.Server.Bind)
	if bind.To4() == nil {
		loop = "::1"
	}
	if bind.IsLoopback() {
		loop = cfg.Server.Bind
	}
	listeners := []net.Listener{listener}
	if !bind.IsLoopback() && !bind.IsUnspecified() {
		local, err := net.Listen("tcp", net.JoinHostPort(loop, strconv.Itoa(cfg.Server.Port)))
		if err != nil {
			return fmt.Errorf("listen local control: %w", err)
		}
		defer local.Close()
		listeners = append(listeners, local)
	}
	instance := service.Instance{Address: net.JoinHostPort(loop, strconv.Itoa(cfg.Server.Port)), ListenAddress: cfg.Server.Address(), ID: a.InstanceID, PID: os.Getpid()}
	if err := a.Store.WriteJSON("instance.json", instance); err != nil {
		return err
	}
	defer service.RemoveInstance(a.Store.Dir)
	httpServer := &http.Server{Handler: server.New(a, web.Assets()), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	done := make(chan error, len(listeners))
	for _, l := range listeners {
		go func() { done <- httpServer.Serve(l) }()
	}
	if err := a.Updater.ServiceStarted(a.PanelUpdateRestoreID, a.Tunnels); err != nil {
		return fmt.Errorf("complete CFPanel update startup recovery: %w", err)
	}
	select {
	case <-a.Shutdown:
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return httpServer.Shutdown(ctx)
	default:
	}
	restoreCtx, cancelRestore := context.WithCancel(context.Background())
	restoreDone := make(chan struct{})
	go func() {
		defer close(restoreDone)
		if !a.StartupRecovered {
			_ = a.Tunnels.Restore(restoreCtx)
		}
	}()
	defer func() { cancelRestore(); <-restoreDone }()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(signals)
	checks, cancelChecks := context.WithCancel(context.Background())
	checksDone := make(chan struct{})
	go func() { defer close(checksDone); periodicCheck(checks, a) }()
	defer func() { cancelChecks(); <-checksDone }()
	fmt.Printf("CFPanel %s listening on %s\n", version, cfg.Server.Address())
	select {
	case <-signals:
	case <-a.Shutdown:
	case err := <-done:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	a.RequestShutdown()
	cancelChecks()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return httpServer.Shutdown(ctx)
}
func periodicCheck(ctx context.Context, a *app.App) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			v := a.Cloudflared.CachedInfo()
			if v.CheckedAt.IsZero() || time.Since(v.CheckedAt) >= time.Duration(a.Config().Cloudflared.CheckIntervalHours)*time.Hour {
				_, _ = a.Cloudflared.Check(ctx, "")
			}
			if a.Updater.CheckIntervalDue(a.Config().Update.CheckIntervalHours) {
				_, _ = a.Updater.Check(ctx, "")
			}
		}
	}
}

func configCommand(dir string, args []string) error {
	if len(args) == 1 && args[0] == "example" {
		return printJSON(config.Default())
	}
	if len(args) == 0 {
		return errors.New("usage: config show|example|set KEY VALUE")
	}
	var c config.Config
	client, connectErr := service.Connect(dir)
	var s *store.Store
	if connectErr == nil {
		b, err := client.Request("GET", "/api/config", nil)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(b, &c); err != nil {
			return err
		}
	} else {
		var err error
		s, err = store.Open(dir)
		if err != nil {
			return err
		}
		defer s.Close()
		c, err = config.Load(s)
		if err != nil {
			return err
		}
	}
	previous := c
	if len(args) == 1 && args[0] == "show" {
		return printJSON(c)
	}
	if len(args) != 3 || args[0] != "set" {
		return errors.New("usage: config set KEY VALUE")
	}
	value := args[2]
	switch args[1] {
	case "server.bind":
		c.Server.Bind = value
	case "server.port":
		port, err := strconv.Atoi(value)
		if err != nil {
			return err
		}
		c.Server.Port = port
	case "server.publicBaseUrl":
		c.Server.PublicBaseURL = value
	case "cloudflared.binaryMode":
		c.Cloudflared.BinaryMode = value
	case "cloudflared.externalPath":
		c.Cloudflared.ExternalPath = value
	case "runtime.mode":
		c.Runtime.Mode = value
	case "runtime.systemdScope":
		c.Runtime.SystemdScope = value
	default:
		return errors.New("unsupported configuration key")
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if client != nil {
		b, err := client.Request("PATCH", "/api/config", c)
		if err == nil {
			fmt.Print(string(b))
		}
		return err
	}
	if c.Runtime.Mode != previous.Runtime.Mode || c.Runtime.SystemdScope != previous.Runtime.SystemdScope {
		managed, err := hasManagedTunnelState(s)
		if err != nil {
			return fmt.Errorf("cannot verify local tunnels before changing runtime mode: %w", err)
		}
		if managed {
			return errors.New("runtime mode or systemd scope cannot change while managed tunnels exist")
		}
	}
	c.Revision++
	if err := s.WriteJSON("config.json", c); err != nil {
		return err
	}
	return printJSON(c)
}

func hasManagedTunnelState(s *store.Store) (bool, error) {
	root, err := s.Mkdir("tunnels")
	if err != nil {
		return false, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			return false, errors.New("symbolic link in tunnel data directory")
		}
		if !entry.IsDir() {
			continue
		}
		data, err := s.Read(filepath.Join("tunnels", entry.Name(), "state.json"), 64<<10)
		if err != nil {
			return false, err
		}
		var state struct {
			Ownership string `json:"ownership"`
		}
		if err := json.Unmarshal(data, &state); err != nil {
			return false, err
		}
		if state.Ownership == "managed" {
			return true, nil
		}
	}
	return false, nil
}

func authCommand(dir string, args []string) error {
	if len(args) != 1 || args[0] != "reset" {
		return errors.New("usage: auth reset")
	}
	if client, err := service.Connect(dir); err == nil {
		_, err := client.Request("POST", "/api/control/reset", nil)
		return err
	}
	s, err := store.Open(dir)
	if err != nil {
		return err
	}
	defer s.Close()
	manager, err := auth.Open(s)
	if err != nil {
		return err
	}
	return manager.Reset()
}
func printJSON(value any) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err == nil {
		fmt.Println(string(b))
	}
	return err
}
