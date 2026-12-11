package tunnel

import (
	"context"
	"errors"

	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type LocalSettingsPatch struct {
	Revision    int64  `json:"revision"`
	DisplayName string `json:"displayName"`
	Protocol    string `json:"protocol"`
}

func (m *Manager) PatchLocalSettings(run *tasks.Run, id string, p LocalSettingsPatch) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	state, err := readState(m.store, id)
	if err != nil {
		return nil, err
	}
	if state.Revision != p.Revision {
		return nil, config.ErrRevision
	}
	if state.Ownership != "managed" {
		return nil, ErrNotManaged
	}
	if !validProtocol(p.Protocol) || len(p.DisplayName) > 128 || !safeDisplayName(p.DisplayName) {
		return nil, ErrInvalidInput
	}
	if err := run.Phase("saving_local_settings", false); err != nil {
		return nil, err
	}
	next := state
	next.Protocol, next.DisplayName = p.Protocol, p.DisplayName
	next.Revision++
	next.RestartRequired = state.RestartRequired || state.Protocol != next.Protocol && (m.runtime.Active(id) || runtimeIsActive(m.runtimeState(id)))
	if err := m.saveConfiguration(state, next, "local_settings", nil); err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "revision": next.Revision, "restartRequired": next.RestartRequired, "cloudResourcesUnchanged": true}, nil
}

func creationRouting(in Input) (Routing, error) {
	r, err := normalizeRouting(Routing{ConfigMode: routingMode(in.ConfigMode), OriginURL: in.OriginURL, Ingress: in.Ingress, OriginRequest: in.OriginRequest})
	if err != nil {
		return Routing{}, err
	}
	if in.ConfigSource == "cloudflare" {
		if r.ConfigMode == RoutingSimple {
			r = Routing{ConfigMode: RoutingIngress, OriginRequest: r.OriginRequest, Ingress: &Ingress{Rules: []IngressRule{}, Fallback: IngressService{Service: r.OriginURL}}}
		}
		if _, err := mergeCloudRouting([]byte(`{}`), r); err != nil {
			return Routing{}, err
		}
	}
	return r, nil
}

func (m *Manager) configureCreatedRemote(ctx context.Context, run *tasks.Run, stage string, intent *createIntent, id string) error {
	r, err := creationRouting(intent.Input)
	if err != nil {
		return err
	}
	_, c, err := m.readRemoteConfiguration(ctx, id)
	if err != nil {
		return err
	}
	canonical, err := canonicalCloudConfig(c.Config)
	if err != nil {
		return err
	}
	target, err := mergeCloudRouting(c.Config, r)
	if err != nil {
		return err
	}
	state, err := readState(m.store, id)
	if err != nil {
		return err
	}
	intent.RemoteConfigDigest = archiveDigest(target)
	if err = m.setCreatePhase(stage, intent, "configuring_remote", id); err != nil {
		return err
	}
	if _, err = m.writeRemoteConfiguration(ctx, run, id, RemoteConfigurationPatch{Revision: state.Revision, Version: *c.Version, Digest: archiveDigest(canonical), Routing: r}); err != nil {
		return err
	}
	return m.setCreatePhase(stage, intent, "remote_configured", id)
}

func (m *Manager) verifyCreatedRemote(ctx context.Context, intent createIntent, id string) error {
	pending, err := m.remoteIntent(id)
	if err != nil {
		return err
	}
	if pending != nil {
		result, err := m.verifyRemoteConfiguration(ctx, id, pending, "")
		if err != nil {
			return err
		}
		if result["remoteVerified"] != true {
			return errors.New("cloud configuration remains unverified; no write was replayed")
		}
	}
	_, c, err := m.readRemoteConfiguration(ctx, id)
	if err != nil {
		return err
	}
	canonical, err := canonicalCloudConfig(c.Config)
	if err != nil {
		return err
	}
	if intent.RemoteConfigDigest == "" || archiveDigest(canonical) != intent.RemoteConfigDigest {
		return errors.New("cloud configuration changed or remains uncertain; no write was replayed")
	}
	return nil
}
