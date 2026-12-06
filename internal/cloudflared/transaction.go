package cloudflared

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

type BinarySwitchPlan struct {
	TaskID            string `json:"taskId"`
	HadBinary         bool   `json:"hadBinary"`
	OldDigest         string `json:"oldDigest,omitempty"`
	NewDigest         string `json:"newDigest"`
	OldVersion        string `json:"oldVersion,omitempty"`
	NewVersion        string `json:"newVersion"`
	Method            string `json:"method,omitempty"`
	PackageVersion    string `json:"packageVersion,omitempty"`
	OldPackageVersion string `json:"oldPackageVersion,omitempty"`
}

func (p BinarySwitchPlan) Valid() bool {
	id, err := hex.DecodeString(p.TaskID)
	if err != nil || len(id) != 12 || !ValidTag(p.NewVersion) {
		return false
	}
	if p.Method == "pkg" {
		version, err := packageVersion(p.PackageVersion)
		return err == nil && version == p.NewVersion && p.NewDigest == "" && p.OldDigest == "" && (p.OldVersion == "" || ValidTag(p.OldVersion)) && (p.HadBinary && ValidPackageVersion(p.OldPackageVersion) || !p.HadBinary && p.OldPackageVersion == "")
	}
	if p.Method != "" || p.PackageVersion != "" || p.OldPackageVersion != "" {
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
	if plan.Method == "pkg" {
		if m.Package == nil {
			return errors.New("Termux package recovery requires pkg mode")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		version, capabilities, err := m.Inspect(ctx, m.Binary())
		if err != nil {
			return err
		}
		if installedNew && m.RequiresIngress != nil && m.RequiresIngress() && !capabilities.Ingress {
			return errors.New("installed cloudflared lacks ingress required by a managed tunnel")
		}
		installed, err := m.Package.InstalledVersion(ctx)
		if err != nil {
			return err
		}
		if installed == plan.PackageVersion && Compare(version, plan.NewVersion) == 0 || !installedNew && plan.OldPackageVersion != "" && installed == plan.OldPackageVersion && plan.OldVersion != "" && Compare(version, plan.OldVersion) == 0 {
			return nil
		}
		return errors.New("installed Termux package does not match the recorded version; repair pkg locally")
	}
	if m.Package != nil {
		return errors.New("file recovery cannot replace a pkg-managed binary")
	}
	if _, err := m.Store.Mkdir("bin"); err != nil {
		return err
	}
	digest, err := binaryDigest(m.Store.Path(filepath.Join("bin", managedName())))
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
	if plan.Method == "pkg" {
		return m.VerifySwitch(plan, false)
	}
	if m.Package != nil {
		return errors.New("file recovery cannot replace a pkg-managed binary")
	}
	dir, err := m.Store.Mkdir("bin")
	if err != nil {
		return err
	}
	target, backup := filepath.Join(dir, managedName()), filepath.Join(dir, previousName())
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
		if err := replaceBinary(backup, target); err != nil {
			return err
		}
	} else if err := m.Store.Remove(filepath.Join("bin", managedName())); err != nil {
		return err
	}
	m.Invalidate()
	return store.SyncDirectory(dir)
}
