package cloudflared

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/liyw0205/cfpanel/internal/store"
)

type BinarySwitchPlan struct {
	TaskID     string `json:"taskId"`
	HadBinary  bool   `json:"hadBinary"`
	OldDigest  string `json:"oldDigest,omitempty"`
	NewDigest  string `json:"newDigest"`
	OldVersion string `json:"oldVersion,omitempty"`
	NewVersion string `json:"newVersion"`
}

func (p BinarySwitchPlan) Valid() bool {
	id, err := hex.DecodeString(p.TaskID)
	if err != nil || len(id) != 12 || !ValidTag(p.NewVersion) {
		return false
	}
	digest := func(value string) bool {
		data, err := hex.DecodeString(value)
		return err == nil && len(data) == sha256.Size
	}
	return digest(p.NewDigest) && (p.HadBinary && digest(p.OldDigest) || !p.HadBinary && p.OldDigest == "")
}

func binaryDigest(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > MaxBinarySize {
		return "", errors.New("invalid binary file for integrity check")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, MaxBinarySize+1))
	if err != nil {
		return "", err
	}
	if n > MaxBinarySize || n != info.Size() {
		return "", errors.New("binary changed during integrity check")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (m *Manager) VerifySwitch(plan BinarySwitchPlan, installedNew bool) error {
	if !plan.Valid() || m.Config().Cloudflared.BinaryMode != "managed" {
		return errors.New("invalid managed binary recovery plan")
	}
	if _, err := m.Store.Mkdir("bin"); err != nil {
		return err
	}
	digest, err := binaryDigest(m.Store.Path("bin/cloudflared"))
	if !installedNew && !plan.HadBinary && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	want := plan.OldDigest
	if installedNew {
		want = plan.NewDigest
	}
	if digest != want {
		return errors.New("managed binary does not match recovery digest")
	}
	return nil
}

func (m *Manager) RollbackSwitch(plan BinarySwitchPlan) error {
	if !plan.Valid() || m.Config().Cloudflared.BinaryMode != "managed" {
		return errors.New("invalid managed binary recovery plan")
	}
	dir, err := m.Store.Mkdir("bin")
	if err != nil {
		return err
	}
	target, backup := filepath.Join(dir, "cloudflared"), filepath.Join(dir, "cloudflared.previous")
	digest, err := binaryDigest(target)
	if errors.Is(err, os.ErrNotExist) && !plan.HadBinary {
		return nil
	}
	if err != nil {
		return err
	}
	if plan.HadBinary && digest == plan.OldDigest {
		return store.SyncDirectory(dir)
	}
	if digest != plan.NewDigest {
		return errors.New("unknown binary digest; refusing to overwrite recovery evidence")
	}
	if plan.HadBinary {
		previous, err := binaryDigest(backup)
		if err != nil {
			return err
		}
		if previous != plan.OldDigest {
			return errors.New("previous binary digest mismatch; rollback refused")
		}
		if err := os.Rename(backup, target); err != nil {
			return err
		}
	} else if err := m.Store.Remove("bin/cloudflared"); err != nil {
		return err
	}
	m.Invalidate()
	return store.SyncDirectory(dir)
}
