package tunnel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/liyw0205/cfpanel/internal/store"
)

type processIdentity struct {
	PID        int    `json:"pid"`
	Group      int    `json:"group"`
	BootID     string `json:"bootId"`
	StartTicks uint64 `json:"startTicks"`
	Platform   string `json:"platform,omitempty"`
}

func validProcessIdentity(identity processIdentity) bool {
	if identity.PID <= 1 || identity.PID == os.Getpid() || identity.Group != identity.PID || identity.StartTicks == 0 {
		return false
	}
	if runtime.GOOS == "windows" {
		return identity.Platform == "windows" && identity.BootID == ""
	}
	return identity.Platform == "" && len(identity.BootID) == 36
}

type processRecord struct {
	Schema    int             `json:"schema"`
	DataDir   string          `json:"dataDir"`
	Identity  processIdentity `json:"identity"`
	Arguments []string        `json:"arguments"`
	Snapshot  runningTunnel   `json:"snapshot"`
}

func runtimeRecordPath(id string) string { return filepath.Join("tunnels", id, "runtime.json") }

func validProcessRecord(s *store.Store, id string, record processRecord) bool {
	identity, snapshot := record.Identity, record.Snapshot
	if record.Schema != 1 || record.DataDir != s.Dir || !validID(id) || snapshot.ID != id || !validProcessIdentity(identity) {
		return false
	}
	if !filepath.IsAbs(snapshot.Binary) || strings.ContainsAny(snapshot.Binary, "\r\n\x00") || len(snapshot.Configuration) == 0 || len(snapshot.Configuration) > 64<<10 {
		return false
	}
	want := []string{snapshot.Binary, "--no-autoupdate", "tunnel", "--config", s.Path(filepath.Join("tunnels", id, "runtime.yml")), "run", id}
	return slices.Equal(record.Arguments, want)
}

func (r *Runtime) reclaim(ctx context.Context, id string) error {
	var record processRecord
	if err := r.store.ReadJSON(runtimeRecordPath(id), &record); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if !validProcessRecord(r.store, id, record) {
		return errors.New("invalid persisted tunnel process identity")
	}
	if err := reclaimProcess(ctx, record); err != nil {
		return err
	}
	return r.store.Remove(runtimeRecordPath(id))
}

func (r *Runtime) Reclaim(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	entries, err := os.ReadDir(r.store.Path("tunnels"))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !validID(entry.Name()) {
			continue
		}
		if r.processes[entry.Name()] != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.reclaim(ctx, entry.Name()); err != nil {
			return err
		}
	}
	return nil
}
