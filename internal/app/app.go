package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/liyw0205/cfpanel/internal/apps"
	"github.com/liyw0205/cfpanel/internal/auth"
	"github.com/liyw0205/cfpanel/internal/backup"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/panelupdate"
	"github.com/liyw0205/cfpanel/internal/service"
	"github.com/liyw0205/cfpanel/internal/sourcebuild"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tasks"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

type App struct {
	Store                *store.Store
	Auth                 *auth.Manager
	Backups              *backup.Manager
	Tasks                *tasks.Manager
	Cloudflared          *cloudflared.Manager
	Accounts             *cloudflared.AccountRegistry
	Apps                 *apps.Manager
	SourceBuild          *sourcebuild.Manager
	Cloudflare           *cloudflared.Account
	Tunnels              *tunnel.Manager
	Updater              *panelupdate.Manager
	PanelService         *service.PanelSystemd
	PanelUpdateRestoreID string
	Version              string
	InstanceID           string
	StartedAt            time.Time
	ListeningServer      config.Server
	StartupRecovered     bool
	Shutdown             chan struct{}
	mu                   sync.RWMutex
	config               config.Config
	control              string
	shutdownOnce         sync.Once
}

func Open(dir, version string) (a *App, err error) {
	s, err := store.Open(dir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			if !errors.Is(err, panelupdate.ErrRollbackScheduled) {
				if recoveryErr := panelupdate.FailedStartup(s, version, err); recoveryErr != nil {
					err = errors.Join(err, recoveryErr)
				}
			}
			s.Close()
		}
	}()
	if err := panelupdate.RecoverBeforeOpen(s, version); err != nil {
		return nil, err
	}
	if err := backup.Recover(s); err != nil {
		return nil, err
	}
	cfg, err := config.Load(s)
	if err != nil {
		return nil, err
	}
	am, err := auth.Open(s)
	if err != nil {
		return nil, err
	}
	key, err := s.Read("control.key", 1024)
	if errors.Is(err, os.ErrNotExist) {
		key = []byte(store.Secret())
		err = s.Write("control.key", key)
	}
	if err != nil {
		return nil, err
	}
	if len(key) != 64 {
		return nil, errors.New("invalid local control key")
	}
	tm, err := tasks.Open(s)
	if err != nil {
		return nil, err
	}
	a = &App{Store: s, Auth: am, Tasks: tm, Version: version, InstanceID: store.Secret(), StartedAt: time.Now().UTC(), ListeningServer: cfg.Server, Shutdown: make(chan struct{}), config: cfg, control: string(key)}
	a.Backups = backup.New(s)
	a.PanelService = service.NewPanelSystemd(s.Dir)
	cf, err := cloudflared.New(s, a.Config)
	if err != nil {
		tm.Close()
		return nil, err
	}
	a.Cloudflared = cf
	a.Accounts, err = cloudflared.NewAccountRegistry(s, cf)
	if err != nil {
		tm.Close()
		return nil, err
	}
	a.Cloudflare = a.Accounts.Legacy()
	a.Apps = apps.New(s, a.Accounts)
	a.SourceBuild = sourcebuild.New(s)
	a.Apps.ResolveBuild = func(id string) (sourcebuild.Result, error) {
		task, err := a.Tasks.Get(id)
		if err != nil || task.Kind != "apps.source.build" || task.State != "succeeded" || task.Result["artifactReady"] != true {
			return sourcebuild.Result{}, tasks.ErrNotFound
		}
		return a.SourceBuild.Result(id)
	}
	a.Apps.BeforeBuildSource = func() error { return a.upgradeSchema(26) }
	a.Apps.BeforeBuildAssets = func() error { return a.upgradeSchema(27) }
	a.Apps.BeforeBuildServices = func() error { return a.upgradeSchema(33) }
	a.Apps.BeforeBuildQueues = func() error { return a.upgradeSchema(38) }
	a.Apps.BeforeBuildQueueConsumers = func() error { return a.upgradeSchema(41) }
	a.Apps.BeforeBuildResources = func() error { return a.upgradeSchema(44) }
	a.Apps.BeforeVariables = func() error { return a.upgradeSchema(45) }
	a.Apps.BeforeBuildDurableObjects = func() error { return a.upgradeSchema(46) }
	a.Apps.BeforeWrite = a.UpgradeAppsSchema
	a.Apps.BeforeTokenWrite = func() error { return a.upgradeSchema(20) }
	a.Apps.BeforeGlobalWrite = a.Accounts.HasAnyPendingDNSWrites
	a.Apps.BeforeRecordWrite = a.UpgradeApplicationRecordsSchema
	a.Apps.BeforeDomainWrite = func() error { return a.upgradeSchema(5) }
	a.Apps.BeforeWorkerUpdate = func() error { return a.upgradeSchema(6) }
	a.Apps.BeforeWorkerBundle = func() error { return a.upgradeSchema(7) }
	a.Apps.BeforeWorkerResources = func() error { return a.upgradeSchema(8) }
	a.Apps.BeforeWorkerServices = func() error { return a.upgradeSchema(32) }
	a.Apps.BeforeWorkerQueues = func() error { return a.upgradeSchema(38) }
	a.Apps.BeforeWorkerQueueDelay = func() error { return a.upgradeSchema(43) }
	a.Apps.BeforeWorkerDO = func() error { return a.upgradeSchema(34) }
	a.Apps.BeforeWorkerClasses = func() error { return a.upgradeSchema(35) }
	a.Apps.BeforeWorkerLiveExports = func() error { return a.upgradeSchema(36) }
	a.Apps.BeforeWorkerClassUpdate = func() error { return a.upgradeSchema(37) }
	a.Apps.BeforeResourceCreate = func() error { return a.upgradeSchema(25) }
	a.Apps.BeforeQueueWrite = func() error { return a.upgradeSchema(39) }
	a.Apps.BeforeQueueConsumerWrite = func() error { return a.upgradeSchema(40) }
	a.Apps.BeforeResourceInventory = func() error { return a.upgradeSchema(28) }
	a.Apps.BeforeKVWrite = func() error { return a.upgradeSchema(29) }
	a.Apps.BeforeD1Write = func() error { return a.upgradeSchema(30) }
	a.Apps.BeforeR2Write = func() error { return a.upgradeSchema(31) }
	a.Apps.BeforeWorkerAccess = func() error { return a.upgradeSchema(9) }
	a.Apps.BeforeWorkerCrons = func() error { return a.upgradeSchema(47) }
	a.Apps.BeforeWorkerStreamingTail = func() error { return a.upgradeSchema(50) }
	a.Apps.BeforeWorkerObservability = func() error { return a.upgradeSchema(51) }
	a.Apps.BeforeWorkerDelete = func() error { return a.upgradeSchema(10) }
	a.Apps.BeforeWorkerHistory = func() error { return a.upgradeSchema(11) }
	a.Apps.BeforeVersionSnapshot = func() error { return a.upgradeSchema(48) }
	a.Apps.BeforeWorkerConfiguration = func() error { return a.upgradeSchema(52) }
	a.Apps.BeforeWorkerConfigurationRestore = func() error { return a.upgradeSchema(53) }
	a.Apps.BeforeVersionUpdate = func() error { return a.upgradeSchema(49) }
	a.Apps.BeforeWorkerAssets = func() error { return a.upgradeSchema(21) }
	a.Apps.BeforePagesWrite = func() error { return a.upgradeSchema(12) }
	a.Apps.BeforePagesDomainWrite = func() error { return a.upgradeSchema(13) }
	a.Apps.BeforePagesConfigWrite = func() error { return a.upgradeSchema(14) }
	a.Apps.BeforePagesResources = func() error { return a.upgradeSchema(15) }
	a.Apps.BeforePagesServices = func() error { return a.upgradeSchema(42) }
	a.Apps.BeforePagesFunctions = func() error { return a.upgradeSchema(16) }
	a.Apps.BeforePagesDelete = func() error { return a.upgradeSchema(17) }
	a.Apps.BeforePagesBuild = func() error { return a.upgradeSchema(18) }
	a.Apps.BeforePagesOperation = func() error { return a.upgradeSchema(19) }
	a.Apps.BeforePagesDomainDNS = func() error { return a.upgradeSchema(22) }
	a.Apps.BeforeWorkerDeletePlan = func() error { return a.upgradeSchema(23) }
	a.Apps.BeforeWorkerRollback = func() error { return a.upgradeSchema(24) }
	a.Accounts.BeforeDelete = a.Apps.CheckAccountUnused
	a.Tunnels, err = tunnel.New(s, a.Cloudflare, cf, a.Config)
	if err != nil {
		tm.Close()
		return nil, err
	}
	a.Tunnels.SetAccountRegistry(a.Accounts)
	a.Tunnels.SetIngressSchemaUpgrade(a.UpgradeIngressSchema)
	a.Tunnels.SetOriginSchemaUpgrade(func() error { return a.upgradeSchema(54) })
	a.Tunnels.SetMaintenanceSchemaUpgrade(func() error { return a.upgradeSchema(55) })
	cf.RequiresIngress = a.Tunnels.HasIngressRouting
	cf.SwitchRuntime = a.Tunnels.SwitchBinary
	cf.BeforeInstall = func() error {
		if err := backup.CheckPending(s); err != nil {
			return err
		}
		return a.Tunnels.CheckUpdateRecovery()
	}
	a.Updater, err = panelupdate.Open(s, version)
	if err != nil {
		tm.Close()
		_ = a.Tunnels.Close()
		return nil, err
	}
	a.Updater.Snapshot = a.Tunnels.PanelUpdateSnapshot
	a.Updater.SetChannel(a.Config().Update.Channel)
	a.Updater.CanStart = func() error {
		if err := backup.CheckPending(s); err != nil {
			return err
		}
		if err := a.Tunnels.CheckMigrationRecovery(); err != nil {
			return err
		}
		if err := a.Tunnels.CheckUpdateRecovery(); err != nil {
			return err
		}
		for _, task := range tm.List() {
			if task.State == "queued" || task.State == "running" || task.State == "waiting_user" || task.State == "cancelling" {
				return tasks.ErrBusy
			}
		}
		return nil
	}
	a.Updater.Shutdown = a.RequestShutdown
	recoveryCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	a.StartupRecovered, err = a.Tunnels.Recover(recoveryCtx, tm)
	if err == nil {
		updateID, snapshots, hasPanelUpdate, pendingErr := a.Updater.PendingRuntime()
		if pendingErr != nil {
			err = pendingErr
		} else if hasPanelUpdate {
			a.PanelUpdateRestoreID = updateID
			err = a.Tunnels.RestorePanelUpdate(recoveryCtx, updateID, snapshots)
		}
	}
	cancel()
	if err != nil {
		a.Updater.Close()
		tm.Close()
		_ = a.Tunnels.Close()
		return nil, fmt.Errorf("startup recovery: %w", err)
	}
	return a, nil
}
func (a *App) Config() config.Config { a.mu.RLock(); defer a.mu.RUnlock(); return a.config }
func (a *App) PublicConfig() config.Config {
	c := a.Config()
	c.Cloudflared.ExternalPath = ""
	return c
}

func (a *App) UpgradeIngressSchema() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := backup.CheckPending(a.Store); err != nil {
		return err
	}
	if a.Updater != nil && a.Updater.Busy() {
		return tasks.ErrBusy
	}
	if a.config.SchemaVersion >= 2 {
		return nil
	}
	next := a.config
	next.SchemaVersion = 2
	next.Revision++
	if err := next.Validate(); err != nil {
		return err
	}
	if err := a.Store.WriteJSON("config.json", next); err != nil {
		return err
	}
	a.config = next
	return nil
}

func (a *App) UpgradeAppsSchema() error {
	return a.upgradeSchema(3)
}

func (a *App) UpgradeTokenSchema() error { return a.upgradeSchema(20) }

func (a *App) UpgradeApplicationRecordsSchema() error {
	return a.upgradeSchema(4)
}

func (a *App) upgradeSchema(schema int) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := backup.CheckPending(a.Store); err != nil {
		return err
	}
	if a.Updater != nil && a.Updater.Busy() {
		return tasks.ErrBusy
	}
	if a.config.SchemaVersion >= schema {
		return nil
	}
	next := a.config
	next.SchemaVersion = schema
	next.Revision++
	if err := a.Store.WriteJSON("config.json", next); err != nil {
		return err
	}
	a.config = next
	return nil
}

func (a *App) Patch(c config.Config, local bool) (config.Config, bool, error) {
	a.mu.Lock()
	if err := backup.CheckPending(a.Store); err != nil {
		a.mu.Unlock()
		return config.Config{}, false, err
	}
	if err := a.Tunnels.CheckMigrationRecovery(); err != nil {
		a.mu.Unlock()
		return config.Config{}, false, err
	}
	if c.Revision != a.config.Revision || c.SchemaVersion != a.config.SchemaVersion {
		a.mu.Unlock()
		return config.Config{}, false, config.ErrRevision
	}
	runtimeChanged := c.Runtime.Mode != a.config.Runtime.Mode || c.Runtime.SystemdScope != a.config.Runtime.SystemdScope
	if a.Updater.Busy() || a.Tasks.Busy("cloudflared") || a.Tasks.UsingCLI() || (runtimeChanged && a.Tunnels.HasManagedTunnels()) {
		a.mu.Unlock()
		return config.Config{}, false, tasks.ErrBusy
	}
	if !local {
		if c.Cloudflared.ExternalPath != "" {
			a.mu.Unlock()
			return config.Config{}, false, errors.New("external path can only be configured locally")
		}
		c.Cloudflared.ExternalPath = a.config.Cloudflared.ExternalPath
	}
	c.Revision++
	if err := c.Validate(); err != nil {
		a.mu.Unlock()
		return config.Config{}, false, err
	}
	if err := a.Store.WriteJSON("config.json", c); err != nil {
		a.mu.Unlock()
		return config.Config{}, false, err
	}
	a.config = c
	a.Updater.SetChannel(c.Update.Channel)
	a.mu.Unlock()
	a.Cloudflared.Invalidate()
	return a.PublicConfig(), c.Server != a.ListeningServer, nil
}
func (a *App) CheckControl(key string) bool { return auth.ConstantEqual(key, a.control) }
func (a *App) RequestShutdown()             { a.shutdownOnce.Do(func() { close(a.Shutdown) }) }
func (a *App) Close() error {
	a.Updater.Close()
	a.Tasks.Close()
	if err := a.Tunnels.Close(); err != nil {
		_ = a.Store.Close()
		return err
	}
	return a.Store.Close()
}
