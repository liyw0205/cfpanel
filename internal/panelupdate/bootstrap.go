package panelupdate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

var ErrRollbackScheduled = errors.New("CFPanel startup update rollback scheduled")

func pendingRollbackRuntime(s *store.Store, state State) (bool, error) {
	info, err := s.Stat("updates/cfpanel/runtime.json")
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxPlanSize {
		return false, errors.New("unsafe CFPanel rollback runtime record")
	}
	data, err := s.Read("updates/cfpanel/runtime.json", maxPlanSize)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var record struct {
		Schema  int    `json:"schema"`
		DataDir string `json:"dataDir"`
		ID      string `json:"updateId"`
	}
	if json.Unmarshal(data, &record) != nil || record.Schema != 1 || record.DataDir != s.Dir || record.ID != state.ID {
		return false, errors.New("CFPanel rollback runtime identity is invalid")
	}
	return true, nil
}

func RecoverBeforeOpen(s *store.Store, version string) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return err
	}
	return recoverBeforeOpen(s, executable, version, Target(), launchRollbackHelper)
}

func startupPlan(s *store.Store, executable, version, target string) (State, Plan, string, bool, error) {
	var state State
	info, err := s.Stat(statePath)
	if errors.Is(err, os.ErrNotExist) {
		return state, Plan{}, "", false, nil
	}
	if err != nil {
		return state, Plan{}, "", false, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return state, Plan{}, "", false, errors.New("unsafe CFPanel startup update state")
	}
	data, err := s.Read(statePath, 1<<20)
	if err != nil {
		return state, Plan{}, "", false, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, Plan{}, "", false, err
	}
	if state.Phase != "restarting" && state.Phase != "interrupted" && state.Phase != "rollback" && state.Phase != "rolled_back" {
		return state, Plan{}, "", false, nil
	}
	if state.Phase == "rolled_back" {
		pending, err := pendingRollbackRuntime(s, state)
		if err != nil || !pending {
			return state, Plan{}, "", false, err
		}
	}
	plan, err := readPlanForTarget(s.Dir, state.ID, target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && state.Phase == "interrupted" {
			return state, Plan{}, "", false, nil
		}
		return state, Plan{}, "", false, err
	}
	if executable != plan.Executable {
		return state, plan, "", false, errors.New("CFPanel startup executable does not match the update plan")
	}
	hash, err := hashFile(executable, maxBinarySize)
	if err != nil {
		return state, plan, "", false, err
	}
	if hash != plan.OldHash && (hash != plan.NewHash || version != plan.Version) {
		return state, plan, hash, false, errors.New("CFPanel startup binary matches neither verified side of its update plan")
	}
	return state, plan, hash, true, nil
}

func recoverBeforeOpen(s *store.Store, executable, version, target string, launch func(string, string, string) error) error {
	state, plan, hash, pending, err := startupPlan(s, executable, version, target)
	if err != nil || !pending {
		return err
	}
	if plan.Schema == 1 {
		return nil
	}
	if hash == plan.OldHash {
		if state.Phase == "rollback" {
			if err := restoreData(s, plan); err != nil {
				return fmt.Errorf("restore interrupted CFPanel data rollback: %w", err)
			}
			return recordRollback(s, &state, errors.New("resumed interrupted binary and data rollback"))
		}
		return criticalMatches(plan.Critical, s)
	}
	if state.Phase == "rolled_back" {
		return errors.New("rolled-back CFPanel state still has the new executable installed")
	}
	if err := verifyData(s, plan); err != nil {
		return err
	}
	if state.Phase == "rollback" || criticalMatches(plan.Critical, s) != nil {
		return scheduleRollback(s, state, plan, launch, errors.New("new CFPanel startup cannot preserve its update identity"))
	}
	return nil
}

func scheduleRollback(s *store.Store, state State, plan Plan, launch func(string, string, string) error, cause error) error {
	if err := verifyData(s, plan); err != nil {
		return err
	}
	if err := verifyHelperIdentityAt(plan.Helper, plan); err != nil {
		return err
	}
	backupHash, err := hashFile(plan.Executable+".previous-"+plan.ID, maxBinarySize)
	if err != nil || backupHash != plan.OldHash {
		return errors.New("verified previous CFPanel executable is unavailable for startup rollback")
	}
	if launch == nil {
		return errors.New("CFPanel startup rollback launcher is unavailable")
	}
	state.Phase, state.ChangedAt, state.Error, state.FinishedAt = "rollback", time.Now().UTC(), cause.Error(), nil
	if err := s.WriteJSON(statePath, state); err != nil {
		return err
	}
	if err := launch(plan.Helper, s.Dir, plan.ID); err != nil {
		return fmt.Errorf("launch CFPanel startup rollback helper: %w", err)
	}
	return ErrRollbackScheduled
}

func FailedStartup(s *store.Store, version string, cause error) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return err
	}
	return failedStartup(s, executable, version, Target(), launchRollbackHelper, cause)
}

func failedStartup(s *store.Store, executable, version, target string, launch func(string, string, string) error, cause error) error {
	state, plan, hash, pending, err := startupPlan(s, executable, version, target)
	if err != nil || !pending {
		return err
	}
	if plan.Schema != 2 || hash != plan.NewHash || state.Phase == "rolled_back" {
		return nil
	}
	return scheduleRollback(s, state, plan, launch, cause)
}
