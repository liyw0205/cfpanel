package panelupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/flock"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/service"
	"github.com/liyw0205/cfpanel/internal/store"
	"github.com/liyw0205/cfpanel/internal/tunnel"
)

var updateIDPattern = regexp.MustCompile(`^[a-f0-9]{24}$`)
var errHelperActive = errors.New("another helper owns this CFPanel update")

const maxPlanSize = 32 << 20
const maxRuntimeSnapshots = 256
const maxRuntimeConfiguration = 64 << 10
const healthTimeout = 10 * time.Second
const maxVersionOutput = 256

func copyFile(source, destination string, mode os.FileMode) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("update source is not a regular file")
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	syncErr := out.Sync()
	closeErr := out.Close()
	if err := errors.Join(copyErr, syncErr, closeErr); err != nil {
		_ = os.Remove(destination)
		return err
	}
	return nil
}

func securePlanPath(dir, id string) (string, error) {
	if !updateIDPattern.MatchString(id) {
		return "", errors.New("invalid CFPanel update identifier")
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil || filepath.Clean(real) != filepath.Clean(root) {
		return "", errors.New("update data directory path is not canonical")
	}
	current := root
	for _, part := range []string{"updates", "cfpanel", id, "plan.json"} {
		current = filepath.Join(current, part)
		info, statErr := os.Lstat(current)
		if statErr != nil {
			return "", statErr
		}
		if info.Mode()&os.ModeSymlink != 0 || part != "plan.json" && !info.IsDir() || part == "plan.json" && !info.Mode().IsRegular() {
			return "", errors.New("unsafe CFPanel update plan path")
		}
	}
	return current, nil
}

func readPlan(dir, id string) (Plan, error) {
	return readPlanForTarget(dir, id, runtime.GOOS+"-"+runtime.GOARCH)
}

func readPlanForTarget(dir, id, target string) (Plan, error) {
	path, err := securePlanPath(dir, id)
	if err != nil {
		return Plan{}, err
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return Plan{}, err
	}
	name, err := filepath.Rel(absolute, path)
	if err != nil {
		return Plan{}, err
	}
	data, err := (&store.Store{Dir: absolute}).Read(name, maxPlanSize)
	if err != nil {
		return Plan{}, err
	}
	var plan Plan
	if err := json.Unmarshal(data, &plan); err != nil {
		return Plan{}, err
	}
	if err := validatePlan(plan, absolute, id, target); err != nil {
		return Plan{}, err
	}
	return plan, nil
}

func validatePlan(plan Plan, dir, id, target string) error {
	base := filepath.Join(dir, "updates", "cfpanel", id)
	if !updateIDPattern.MatchString(id) || plan.Schema != 1 && plan.Schema != 2 || plan.ID != id || plan.DataDir != dir || plan.Helper != filepath.Join(base, "helper") || plan.Staged != filepath.Join(base, "new-cfpanel") || !filepath.IsAbs(plan.Executable) || !validVersion(plan.Version) || !SupportedTarget(plan.Target) || plan.Target != target || len(plan.Critical) > maxCriticalFiles || len(plan.Running) > maxRuntimeSnapshots {
		return errors.New("invalid CFPanel update plan")
	}
	for _, snapshot := range plan.Running {
		if len(snapshot.Configuration) == 0 || len(snapshot.Configuration) > maxRuntimeConfiguration {
			return errors.New("CFPanel runtime configuration exceeds plan limit")
		}
	}
	if plan.Schema == 1 && plan.DataBackup != nil {
		return errors.New("legacy CFPanel plan cannot contain data recovery metadata")
	}
	if plan.DataBackup != nil {
		return validateData(plan)
	}
	return nil
}

func writePlan(s *store.Store, plan Plan) error {
	if err := validatePlan(plan, s.Dir, plan.ID, plan.Target); err != nil {
		return err
	}
	data, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return err
	}
	if len(data)+1 > maxPlanSize {
		return errors.New("CFPanel update plan exceeds size limit")
	}
	return s.Write(filepath.Join("updates", "cfpanel", plan.ID, "plan.json"), append(data, '\n'))
}

func verifyHelperIdentity(plan Plan) error {
	running, err := os.Executable()
	if err != nil {
		return err
	}
	return verifyHelperIdentityAt(running, plan)
}

func verifyHelperIdentityAt(running string, plan Plan) error {
	resolved, err := filepath.EvalSymlinks(running)
	if err != nil || filepath.Clean(resolved) != filepath.Clean(plan.Helper) {
		return errors.New("CFPanel update helper path does not match its plan")
	}
	helperHash, err := hashFile(plan.Helper, maxBinarySize)
	if err != nil || helperHash != plan.OldHash {
		return errors.New("CFPanel update helper identity does not match the installed binary")
	}
	return nil
}

func recordRollback(s *store.Store, state *State, cause error) error {
	state.Phase, state.ChangedAt = "rolled_back", time.Now().UTC()
	state.Error = "CFPanel 更新未切换，旧程序保持可用: " + cause.Error()
	now := time.Now().UTC()
	state.FinishedAt = &now
	return s.WriteJSON(statePath, *state)
}

type helperOps struct {
	target       string
	waitTimeout  time.Duration
	pollInterval time.Duration
	sleep        func(time.Duration)
	rename       func(string, string) error
	connect      func(string) (*service.Client, error)
	start        func(string, string) (*service.Client, error)
	stop         func(string) error
	verify       func(*service.Client, Plan) error
	finish       func(*service.Client, string) error
	verifyHelper func(Plan) error
}

type rollbackHelperOps struct {
	target       string
	waitTimeout  time.Duration
	pollInterval time.Duration
	sleep        func(time.Duration)
	rename       func(string, string) error
	connect      func(string) (*service.Client, error)
	start        func(string, string) (*service.Client, error)
	verifySelf   func(Plan) error
}

func lockUpdateHelper(dir, id string) (*flock.Flock, error) {
	if !updateIDPattern.MatchString(id) {
		return nil, errors.New("invalid update helper lock identifier")
	}
	s := &store.Store{Dir: dir}
	name := filepath.Join("updates", "cfpanel", id, "helper.lock")
	info, err := s.Stat(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil && !info.Mode().IsRegular() {
		return nil, errors.New("unsafe update helper lock")
	}
	lease := flock.New(s.Path(name))
	ok, err := lease.TryLock()
	if err != nil || !ok {
		_ = lease.Close()
		if err != nil {
			return nil, err
		}
		return nil, errHelperActive
	}
	return lease, nil
}

func waitForReplacementHelper(s *store.Store, plan Plan) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	return waitForReplacementHelperContext(ctx, s, plan.ID, func(ctx context.Context) (bool, error) {
		client, err := service.Connect(s.Dir)
		if err != nil {
			return false, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+client.Instance.Address+"/readyz", nil)
		if err != nil {
			return false, err
		}
		transport := &http.Transport{Proxy: nil}
		defer transport.CloseIdleConnections()
		health := &http.Client{Transport: transport, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := health.Do(req)
		if err != nil {
			return false, err
		}
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusServiceUnavailable, nil
	})
}

func waitForReplacementHelperContext(ctx context.Context, s *store.Store, id string, stopping func(context.Context) (bool, error)) (bool, error) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		lease, err := lockUpdateHelper(s.Dir, id)
		if err == nil {
			return false, lease.Close()
		}
		if !errors.Is(err, errHelperActive) {
			return false, err
		}
		stop, err := stopping(ctx)
		if err != nil {
			return false, err
		}
		if stop {
			return true, nil
		}
		select {
		case <-ctx.Done():
			return false, fmt.Errorf("CFPanel update helper did not finish: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func RunHelper(dir, id string) error {
	ops := helperOps{
		target:       runtime.GOOS + "-" + runtime.GOARCH,
		connect:      service.Connect,
		start:        service.StartExecutable,
		stop:         service.Stop,
		verify:       verifyNewService,
		finish:       completeNewService,
		verifyHelper: verifyHelperIdentity,
		rename:       os.Rename,
	}
	return runHelper(dir, id, ops)
}

func runHelper(dir, id string, ops helperOps) error {
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	plan, err := readPlanForTarget(absolute, id, ops.target)
	if err != nil {
		return err
	}
	lease, err := lockUpdateHelper(absolute, id)
	if err != nil {
		return err
	}
	defer lease.Close()
	if ops.waitTimeout <= 0 {
		ops.waitTimeout = 45 * time.Second
	}
	if ops.pollInterval <= 0 {
		ops.pollInterval = 100 * time.Millisecond
	}
	if ops.sleep == nil {
		ops.sleep = time.Sleep
	}
	if ops.rename == nil {
		ops.rename = os.Rename
	}
	oldRestarted := false
	restartable := true
	defer func() {
		if !oldRestarted && restartable {
			if _, connectErr := ops.connect(absolute); connectErr != nil {
				if installedHash, hashErr := hashFile(plan.Executable, maxBinarySize); hashErr == nil && installedHash == plan.OldHash {
					if criticalMatches(plan.Critical, &store.Store{Dir: absolute}) == nil {
						_, _ = ops.start(absolute, plan.Executable)
					}
				}
			}
		}
	}()
	if err := ops.verifyHelper(plan); err != nil {
		return err
	}
	deadline := time.Now().Add(ops.waitTimeout)
	var s *store.Store
	for time.Now().Before(deadline) {
		if _, err := ops.connect(absolute); err == nil {
			ops.sleep(ops.pollInterval)
			continue
		}
		if _, err := os.Stat(filepath.Join(absolute, "instance.json")); !errors.Is(err, os.ErrNotExist) {
			ops.sleep(ops.pollInterval)
			continue
		}
		s, err = store.Open(absolute)
		if err == nil {
			break
		}
		ops.sleep(ops.pollInterval)
	}
	if s == nil {
		return errors.New("old CFPanel service did not release its data directory")
	}
	var state State
	if err := s.ReadJSON(statePath, &state); err != nil {
		s.Close()
		return err
	}
	if state.ID != id || state.Phase != "restarting" {
		s.Close()
		return errors.New("CFPanel update state changed before replacement")
	}
	failBeforeSwitch := func(cause error) error {
		persistErr := recordRollback(s, &state, cause)
		closeErr := s.Close()
		return errors.Join(cause, persistErr, closeErr)
	}
	if _, err := s.Mkdir(filepath.Join("updates", "cfpanel")); err != nil {
		return failBeforeSwitch(err)
	}
	runtimeRecord := struct {
		Schema  int                           `json:"schema"`
		DataDir string                        `json:"dataDir"`
		Update  string                        `json:"updateId"`
		Running []tunnel.PanelRuntimeSnapshot `json:"running"`
	}{Schema: 1, DataDir: absolute, Update: id, Running: plan.Running}
	if err := s.WriteJSON("updates/cfpanel/runtime.json", runtimeRecord); err != nil {
		return failBeforeSwitch(err)
	}
	currentOldHash, err := hashFile(plan.Executable, maxBinarySize)
	if err != nil || currentOldHash != plan.OldHash {
		return failBeforeSwitch(errors.New("installed CFPanel binary changed during update"))
	}
	stagedHash, err := hashFile(plan.Staged, maxBinarySize)
	if err != nil || stagedHash != plan.NewHash {
		return failBeforeSwitch(errors.New("staged CFPanel binary changed during update"))
	}
	if err := criticalMatches(plan.Critical, s); err != nil {
		return failBeforeSwitch(err)
	}
	if plan.Schema == 2 {
		if plan.DataBackup == nil {
			plan.DataBackup, err = captureData(s, plan)
			if err != nil {
				return failBeforeSwitch(err)
			}
			if err := writePlan(s, plan); err != nil {
				return failBeforeSwitch(err)
			}
		} else if err := verifyData(s, plan); err != nil {
			return failBeforeSwitch(err)
		}
		if err := dataMatches(s, plan); err != nil {
			return failBeforeSwitch(err)
		}
	}
	replacement := plan.Executable + ".new-" + id
	backup := plan.Executable + ".previous-" + id
	if err := copyFile(plan.Staged, replacement, 0700); err != nil {
		return failBeforeSwitch(err)
	}
	if err := copyFile(plan.Executable, backup, 0700); err != nil {
		_ = os.Remove(replacement)
		return failBeforeSwitch(err)
	}
	backupHash, err := hashFile(backup, maxBinarySize)
	if err != nil || backupHash != plan.OldHash {
		_ = os.Remove(replacement)
		_ = os.Remove(backup)
		return failBeforeSwitch(errors.New("CFPanel rollback copy does not match the installed binary"))
	}
	if err := store.SyncDirectory(filepath.Dir(plan.Executable)); err != nil {
		_ = os.Remove(replacement)
		_ = os.Remove(backup)
		return failBeforeSwitch(err)
	}
	if err := ops.rename(replacement, plan.Executable); err != nil {
		_ = os.Remove(replacement)
		_ = os.Remove(backup)
		return failBeforeSwitch(errors.New("cannot atomically replace installed CFPanel executable; stop external supervisors before updating"))
	}
	restartable = false
	switchErr := store.SyncDirectory(filepath.Dir(plan.Executable))
	s.Close()
	var newClient *service.Client
	startErr := switchErr
	if startErr == nil {
		newClient, startErr = ops.start(absolute, plan.Executable)
	}
	if startErr == nil {
		startErr = ops.verify(newClient, plan)
	}
	if startErr == nil {
		s = &store.Store{Dir: absolute}
		if err := ops.finish(newClient, id); err != nil {
			startErr = fmt.Errorf("publish CFPanel update completion: %w", err)
		} else {
			_ = os.Remove(backup)
			oldRestarted = true
			return nil
		}
	}
	if newClient != nil {
		if err := ops.stop(absolute); err != nil {
			return fmt.Errorf("CFPanel update health check failed and new service could not stop: %w", err)
		}
	}
	s, err = store.Open(absolute)
	if err != nil {
		return err
	}
	state.Phase, state.ChangedAt, state.Error = "rollback", time.Now().UTC(), startErr.Error()
	if err := s.WriteJSON(statePath, state); err != nil {
		closeErr := s.Close()
		return errors.Join(fmt.Errorf("persist CFPanel rollback intent: %w", err), startErr, closeErr)
	}
	if plan.Schema == 2 {
		if err := restoreData(s, plan); err != nil {
			s.Close()
			return fmt.Errorf("CFPanel data rollback failed: %w", err)
		}
	} else if err := criticalMatches(plan.Critical, s); err != nil {
		s.Close()
		return err
	}
	if err = ops.rename(backup, plan.Executable); err != nil {
		s.Close()
		return fmt.Errorf("CFPanel update rollback could not atomically restore the old executable: %w", err)
	}
	if err = store.SyncDirectory(filepath.Dir(plan.Executable)); err != nil {
		s.Close()
		return err
	}
	state.Phase, state.ChangedAt, state.Error = "rolled_back", time.Now().UTC(), "新版本健康检查失败，已恢复旧程序: "+startErr.Error()
	now := time.Now().UTC()
	state.FinishedAt = &now
	if err = s.WriteJSON(statePath, state); err != nil {
		s.Close()
		return err
	}
	s.Close()
	restartable = true
	if _, err := ops.start(absolute, plan.Executable); err != nil {
		return fmt.Errorf("previous CFPanel executable restored but service restart failed: %w", err)
	}
	oldRestarted = true
	return fmt.Errorf("CFPanel update rolled back: %w", startErr)
}

func RunRollbackHelper(dir, id string) error {
	ops := rollbackHelperOps{
		target:       runtime.GOOS + "-" + runtime.GOARCH,
		connect:      service.Connect,
		start:        service.StartExecutable,
		verifySelf:   verifyUpdatedHelperIdentity,
		rename:       os.Rename,
		waitTimeout:  45 * time.Second,
		pollInterval: 100 * time.Millisecond,
		sleep:        time.Sleep,
	}
	return runRollbackHelper(dir, id, ops)
}

func verifyUpdatedHelperIdentity(plan Plan) error {
	running, err := os.Executable()
	if err != nil {
		return err
	}
	running, err = filepath.EvalSymlinks(running)
	if err == nil && filepath.Clean(running) == filepath.Clean(plan.Helper) {
		return verifyHelperIdentityAt(running, plan)
	}
	if err != nil || filepath.Clean(running) != filepath.Clean(plan.Executable) {
		return errors.New("CFPanel rollback helper path does not match its plan")
	}
	runningHash, err := hashFile(plan.Executable, maxBinarySize)
	if err != nil || runningHash != plan.NewHash {
		return errors.New("CFPanel rollback helper binary does not match the new update digest")
	}
	return nil
}

func runRollbackHelper(dir, id string, ops rollbackHelperOps) error {
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	plan, err := readPlanForTarget(absolute, id, ops.target)
	if err != nil {
		return err
	}
	if ops.waitTimeout <= 0 {
		ops.waitTimeout = 45 * time.Second
	}
	if ops.pollInterval <= 0 {
		ops.pollInterval = 100 * time.Millisecond
	}
	if ops.sleep == nil {
		ops.sleep = time.Sleep
	}
	if ops.rename == nil {
		ops.rename = os.Rename
	}
	deadline := time.Now().Add(ops.waitTimeout)
	lease, err := lockUpdateHelper(absolute, id)
	for errors.Is(err, errHelperActive) && time.Now().Before(deadline) {
		ops.sleep(ops.pollInterval)
		lease, err = lockUpdateHelper(absolute, id)
	}
	if err != nil {
		return err
	}
	defer lease.Close()
	oldStarted := false
	defer func() {
		if oldStarted {
			return
		}
		if _, connectErr := ops.connect(absolute); connectErr == nil {
			return
		}
		if installedHash, hashErr := hashFile(plan.Executable, maxBinarySize); hashErr == nil && installedHash == plan.OldHash {
			var state State
			view := &store.Store{Dir: absolute}
			if err := view.ReadJSON(statePath, &state); err == nil && state.ID == id && state.Phase == "rolled_back" && criticalMatches(plan.Critical, view) == nil {
				_, _ = ops.start(absolute, plan.Executable)
			}
		}
	}()
	if err := ops.verifySelf(plan); err != nil {
		return err
	}
	view := &store.Store{Dir: absolute}
	var completed State
	if view.ReadJSON(statePath, &completed) == nil && completed.ID == id && completed.Phase == "rolled_back" {
		if hash, err := hashFile(plan.Executable, maxBinarySize); err == nil && hash == plan.OldHash {
			if _, err := ops.connect(absolute); err == nil {
				return nil
			}
		}
	}
	deadline = time.Now().Add(ops.waitTimeout)
	var s *store.Store
	for time.Now().Before(deadline) {
		if _, err := ops.connect(absolute); err == nil {
			ops.sleep(ops.pollInterval)
			continue
		}
		if _, err := os.Stat(filepath.Join(absolute, "instance.json")); !errors.Is(err, os.ErrNotExist) {
			ops.sleep(ops.pollInterval)
			continue
		}
		s, err = store.Open(absolute)
		if err == nil {
			break
		}
		ops.sleep(ops.pollInterval)
	}
	if s == nil {
		return errors.New("updated CFPanel service did not release its data directory for rollback")
	}
	var state State
	if err := s.ReadJSON(statePath, &state); err != nil {
		s.Close()
		return err
	}
	if state.ID != id || state.Phase != "rollback" && state.Phase != "rolled_back" {
		s.Close()
		return errors.New("CFPanel rollback state changed before recovery")
	}
	if plan.Schema == 2 && state.Phase == "rollback" {
		if err := verifyData(s, plan); err != nil {
			s.Close()
			return err
		}
	} else if err := criticalMatches(plan.Critical, s); err != nil {
		s.Close()
		return err
	}
	currentHash, err := hashFile(plan.Executable, maxBinarySize)
	if err != nil {
		s.Close()
		return err
	}
	if currentHash == plan.NewHash {
		if state.Phase != "rollback" {
			s.Close()
			return errors.New("rolled-back CFPanel state still has the new executable installed")
		}
		backup := plan.Executable + ".previous-" + id
		backupHash, err := hashFile(backup, maxBinarySize)
		if err != nil || backupHash != plan.OldHash {
			s.Close()
			return errors.New("verified previous CFPanel executable is unavailable for rollback")
		}
		state.Phase, state.ChangedAt, state.Error = "rollback", time.Now().UTC(), "resuming interrupted CFPanel binary rollback"
		if err := s.WriteJSON(statePath, state); err != nil {
			s.Close()
			return err
		}
		if plan.Schema == 2 {
			if err := restoreData(s, plan); err != nil {
				s.Close()
				return fmt.Errorf("CFPanel data rollback failed: %w", err)
			}
		}
		if err := ops.rename(backup, plan.Executable); err != nil {
			s.Close()
			return fmt.Errorf("cannot restore previous CFPanel executable: %w", err)
		}
		if err := store.SyncDirectory(filepath.Dir(plan.Executable)); err != nil {
			s.Close()
			return err
		}
	} else if currentHash != plan.OldHash {
		s.Close()
		return errors.New("installed CFPanel executable matches neither side of the rollback plan")
	} else if plan.Schema == 2 && state.Phase == "rollback" {
		if err := restoreData(s, plan); err != nil {
			s.Close()
			return fmt.Errorf("CFPanel data rollback failed: %w", err)
		}
	}
	state.Phase, state.ChangedAt, state.Error = "rolled_back", time.Now().UTC(), "旧版 CFPanel 已恢复"
	now := time.Now().UTC()
	state.FinishedAt = &now
	if err := s.WriteJSON(statePath, state); err != nil {
		s.Close()
		return err
	}
	if err := s.Close(); err != nil {
		return err
	}
	if _, err := ops.start(absolute, plan.Executable); err != nil {
		return fmt.Errorf("previous CFPanel executable restored but service restart failed: %w", err)
	}
	oldStarted = true
	return nil
}

func completeNewService(client *service.Client, id string) error {
	if _, err := client.Request("POST", "/api/control/panel-update/finish", map[string]string{"id": id}); err == nil {
		return nil
	} else {
		data, statusErr := client.Request("GET", "/api/panel-update/state", nil)
		if statusErr != nil {
			return errors.Join(err, statusErr)
		}
		var state State
		if json.Unmarshal(data, &state) == nil && state.ID == id && state.Phase == "succeeded" {
			return nil
		}
		return err
	}
}

func verifyNewService(client *service.Client, plan Plan) error {
	ctx, cancel := context.WithTimeout(context.Background(), healthTimeout)
	defer cancel()
	return verifyNewServiceContext(ctx, client, plan)
}

func verifyNewServiceContext(ctx context.Context, client *service.Client, plan Plan) error {
	if client == nil {
		return errors.New("updated CFPanel service did not start")
	}
	host, rawPort, err := net.SplitHostPort(client.Instance.Address)
	port, portErr := strconv.Atoi(rawPort)
	ip := net.ParseIP(host)
	if err != nil || portErr != nil || ip == nil || !ip.IsLoopback() || port < 1 || port > 65535 || len(client.Instance.ID) != 64 || client.Dir != plan.DataDir {
		return errors.New("updated CFPanel local control identity is invalid")
	}
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	health := &http.Client{Timeout: 3 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+client.Instance.Address+"/readyz", nil)
	if err != nil {
		return err
	}
	resp, err := health.Do(req)
	if err != nil {
		return fmt.Errorf("updated CFPanel readiness request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("updated CFPanel readiness returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1025))
	if err != nil {
		return fmt.Errorf("updated CFPanel readiness response failed: %w", err)
	}
	var ready struct {
		Ready bool `json:"ready"`
	}
	if len(data) > 1024 || json.Unmarshal(data, &ready) != nil || !ready.Ready {
		return errors.New("updated CFPanel service is not ready")
	}
	data, err = client.RequestContext(ctx, "GET", "/api/status", nil)
	if err != nil {
		return err
	}
	var info struct {
		Version    string `json:"version"`
		DataDir    string `json:"dataDir"`
		Port       int    `json:"port"`
		InstanceID string `json:"instanceId"`
	}
	if json.Unmarshal(data, &info) != nil || info.Version != plan.Version || info.DataDir != plan.DataDir || info.InstanceID != client.Instance.ID || info.Port != port {
		return errors.New("updated CFPanel identity check failed")
	}
	s := &store.Store{Dir: plan.DataDir}
	data, err = s.Read("config.json", 1<<20)
	if err != nil {
		return err
	}
	saved := config.Default()
	if json.Unmarshal(data, &saved) != nil || saved.Validate() != nil || saved.Server.Port != port {
		return errors.New("updated CFPanel saved listener identity check failed")
	}
	cmd := exec.CommandContext(ctx, plan.Executable, "version")
	output := &versionOutput{}
	cmd.Stdout = output
	cmd.WaitDelay = 100 * time.Millisecond
	err = cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("updated CFPanel version command failed: %w", err)
	}
	if strings.TrimSpace(output.buffer.String()) != plan.Version {
		return errors.New("updated CFPanel executable reports a different version")
	}
	if err := verifyStaticUI(ctx, health, client.Instance.Address, plan); err != nil {
		return err
	}
	return criticalMatchesContext(ctx, plan.Critical, s)
}

type versionOutput struct{ buffer bytes.Buffer }

func (v *versionOutput) Write(p []byte) (int, error) {
	if v.buffer.Len()+len(p) > maxVersionOutput {
		return 0, errors.New("CFPanel version output exceeds size limit")
	}
	return v.buffer.Write(p)
}
