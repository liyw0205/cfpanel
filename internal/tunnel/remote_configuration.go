package tunnel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
	"github.com/liyw0205/cfpanel/internal/config"
	"github.com/liyw0205/cfpanel/internal/tasks"
)

type RemoteConfigurationPatch struct {
	Revision int64   `json:"revision"`
	Version  int64   `json:"version"`
	Digest   string  `json:"digest"`
	Routing  Routing `json:"routing"`
}

type remoteConfigurationIntent struct {
	Schema    int             `json:"schema"`
	ID        string          `json:"id"`
	AccountID string          `json:"accountId"`
	Baseline  string          `json:"baseline"`
	Target    json.RawMessage `json:"target"`
	CreatedAt time.Time       `json:"createdAt"`
}

func remoteIntentPath(id string) string { return filepath.Join("tunnels", id, "remote-operation.json") }

func (m *Manager) remoteIntent(id string) (*remoteConfigurationIntent, error) {
	data, err := m.store.Read(remoteIntentPath(id), 128<<10)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var intent remoteConfigurationIntent
	if json.Unmarshal(data, &intent) != nil || intent.Schema != 1 || intent.ID != id || len(intent.Target) == 0 || len(intent.Target) > RoutingLimit || len(intent.Baseline) != 64 || intent.CreatedAt.IsZero() {
		return nil, ErrInvalidInput
	}
	return &intent, nil
}

func canonicalCloudConfig(data json.RawMessage) (json.RawMessage, error) {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		data = json.RawMessage(`{}`)
	}
	var value map[string]json.RawMessage
	if json.Unmarshal(data, &value) != nil || value == nil {
		return nil, ErrInvalidInput
	}
	// Recursively canonicalize object keys without rounding JSON numbers.
	var normalize func(json.RawMessage) (json.RawMessage, error)
	normalize = func(raw json.RawMessage) (json.RawMessage, error) {
		raw = bytes.TrimSpace(raw)
		var object map[string]json.RawMessage
		if len(raw) > 0 && raw[0] == '{' {
			if json.Unmarshal(raw, &object) != nil {
				return nil, ErrInvalidInput
			}
			for k, v := range object {
				n, err := normalize(v)
				if err != nil {
					return nil, err
				}
				object[k] = n
			}
			return json.Marshal(object)
		}
		var list []json.RawMessage
		if len(raw) > 0 && raw[0] == '[' {
			if json.Unmarshal(raw, &list) != nil {
				return nil, ErrInvalidInput
			}
			for i, v := range list {
				n, err := normalize(v)
				if err != nil {
					return nil, err
				}
				list[i] = n
			}
			return json.Marshal(list)
		}
		var compact json.RawMessage
		if json.Unmarshal(raw, &compact) != nil {
			return nil, ErrInvalidInput
		}
		return compact, nil
	}
	for key, raw := range value {
		n, err := normalize(raw)
		if err != nil {
			return nil, err
		}
		value[key] = n
	}
	return json.Marshal(value)
}

func cloudOrigin(raw json.RawMessage) (*OriginRequest, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, ErrInvalidInput
	}
	known := map[string]json.RawMessage{}
	for _, key := range []string{"httpHostHeader", "originServerName", "noTLSVerify", "connectTimeout", "tlsTimeout"} {
		if v, ok := fields[key]; ok {
			if key == "connectTimeout" || key == "tlsTimeout" {
				var seconds int64
				if json.Unmarshal(v, &seconds) == nil {
					if seconds == 0 {
						continue
					}
					v, _ = json.Marshal(strconv.FormatInt(seconds, 10) + "s")
				}
			}
			known[key] = v
		}
	}
	data, _ := json.Marshal(known)
	var o OriginRequest
	if json.Unmarshal(data, &o) != nil {
		return nil, ErrInvalidInput
	}
	return &o, nil
}

func cloudRouting(raw json.RawMessage) (Routing, error) {
	var c struct {
		Ingress       []json.RawMessage `json:"ingress"`
		OriginRequest json.RawMessage   `json:"originRequest"`
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		raw = json.RawMessage(`{}`)
	}
	if json.Unmarshal(raw, &c) != nil || len(c.Ingress) > MaxIngressRules {
		return Routing{}, ErrInvalidInput
	}
	o, err := cloudOrigin(c.OriginRequest)
	if err != nil {
		return Routing{}, err
	}
	r := Routing{ConfigMode: RoutingIngress, Ingress: &Ingress{Rules: []IngressRule{}}, OriginRequest: o}
	if len(c.Ingress) == 0 {
		r.Ingress.Fallback.Service = "http_status:404"
	}
	for i, raw := range c.Ingress {
		var rule struct {
			Hostname      string          `json:"hostname"`
			Path          string          `json:"path"`
			Service       string          `json:"service"`
			OriginRequest json.RawMessage `json:"originRequest"`
		}
		if json.Unmarshal(raw, &rule) != nil {
			return Routing{}, ErrInvalidInput
		}
		o, err := cloudOrigin(rule.OriginRequest)
		if err != nil {
			return Routing{}, err
		}
		if i == len(c.Ingress)-1 {
			if rule.Hostname != "" || rule.Path != "" {
				return Routing{}, ErrInvalidInput
			}
			r.Ingress.Fallback = IngressService{rule.Service, o}
		} else {
			r.Ingress.Rules = append(r.Ingress.Rules, IngressRule{fmt.Sprintf("remote-%d", i), rule.Hostname, rule.Path, rule.Service, o})
		}
	}
	return normalizeRouting(r)
}

func mergeCloudOrigin(raw json.RawMessage, o *OriginRequest) (json.RawMessage, error) {
	fields := map[string]json.RawMessage{}
	if len(raw) > 0 && json.Unmarshal(raw, &fields) != nil {
		return nil, ErrInvalidInput
	}
	if fields == nil {
		fields = map[string]json.RawMessage{}
	}
	if o != nil && (o.CAPEM != nil || o.CAPool != nil) {
		return nil, errors.New("custom CA files are configured locally, not distributed to remote connectors")
	}
	known := map[string]json.RawMessage{}
	data, _ := json.Marshal(o)
	_ = json.Unmarshal(data, &known)
	for _, key := range []string{"httpHostHeader", "originServerName", "noTLSVerify", "connectTimeout", "tlsTimeout"} {
		delete(fields, key)
		if v, ok := known[key]; ok {
			if key == "connectTimeout" || key == "tlsTimeout" {
				var duration string
				_ = json.Unmarshal(v, &duration)
				d, err := time.ParseDuration(duration)
				if err != nil {
					return nil, ErrInvalidInput
				}
				v, _ = json.Marshal(int64(d / time.Second))
			}
			fields[key] = v
		}
	}
	return json.Marshal(fields)
}

func mergeCloudRouting(raw json.RawMessage, r Routing) (json.RawMessage, error) {
	r, err := normalizeRouting(r)
	if err != nil || r.ConfigMode != RoutingIngress {
		return nil, ErrInvalidInput
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		raw = json.RawMessage(`{}`)
	}
	var c map[string]json.RawMessage
	if json.Unmarshal(raw, &c) != nil || c == nil {
		return nil, ErrInvalidInput
	}
	var originals []json.RawMessage
	if c["ingress"] != nil && json.Unmarshal(c["ingress"], &originals) != nil {
		return nil, ErrInvalidInput
	}
	defaults, err := mergeCloudOrigin(c["originRequest"], r.OriginRequest)
	if err != nil {
		return nil, err
	}
	c["originRequest"] = defaults
	originalByID := map[string]json.RawMessage{}
	for i, rule := range originals {
		if i < len(originals)-1 {
			originalByID[fmt.Sprintf("remote-%d", i)] = rule
		}
	}
	rules := append([]IngressRule{}, r.Ingress.Rules...)
	rules = append(rules, IngressRule{Service: r.Ingress.Fallback.Service, OriginRequest: r.Ingress.Fallback.OriginRequest})
	result := []json.RawMessage{}
	for i, rule := range rules {
		old := originalByID[rule.ID]
		if i == len(rules)-1 && len(originals) > 0 {
			old = originals[len(originals)-1]
		}
		fields := map[string]json.RawMessage{}
		if len(old) > 0 && json.Unmarshal(old, &fields) != nil {
			return nil, ErrInvalidInput
		}
		origin, err := mergeCloudOrigin(fields["originRequest"], rule.OriginRequest)
		if err != nil {
			return nil, err
		}
		for key, value := range map[string]string{"hostname": rule.Hostname, "path": rule.Path, "service": rule.Service} {
			delete(fields, key)
			if value != "" {
				fields[key], _ = json.Marshal(value)
			}
		}
		fields["originRequest"] = origin
		data, _ := json.Marshal(fields)
		result = append(result, data)
	}
	c["ingress"], _ = json.Marshal(result)
	data, _ := json.Marshal(c)
	if len(data) > RoutingLimit {
		return nil, ErrInvalidInput
	}
	return canonicalCloudConfig(data)
}

func (m *Manager) readRemoteConfiguration(ctx context.Context, id string) (View, cloudflared.TunnelConfiguration, error) {
	item, err := m.Get(id)
	if err != nil {
		return item, cloudflared.TunnelConfiguration{}, err
	}
	account := m.accountFor(item.AccountID)
	if account == nil {
		return item, cloudflared.TunnelConfiguration{}, os.ErrNotExist
	}
	c, err := account.ReadTunnelConfiguration(ctx, id)
	return item, c, err
}

func (m *Manager) RemoteConfiguration(ctx context.Context, run *tasks.Run, id string) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	if err := run.Phase("reading_remote_configuration", true); err != nil {
		return nil, err
	}
	item, c, err := m.readRemoteConfiguration(ctx, id)
	if err != nil {
		return nil, err
	}
	canonical, err := canonicalCloudConfig(c.Config)
	if err != nil {
		return nil, err
	}
	intent, err := m.remoteIntent(id)
	if err != nil {
		return nil, err
	}
	routing, routingErr := cloudRouting(c.Config)
	result := map[string]any{"revision": item.Revision, "version": *c.Version, "digest": archiveDigest(canonical), "source": c.Source, "config": c.Config, "editable": c.Source == "cloudflare" && routingErr == nil, "pending": intent != nil}
	if routingErr == nil {
		result["routing"] = routing
	}
	return result, nil
}

func (m *Manager) WriteRemoteConfiguration(ctx context.Context, run *tasks.Run, id string, p RemoteConfigurationPatch) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	return m.writeRemoteConfiguration(ctx, run, id, p)
}

func (m *Manager) writeRemoteConfiguration(ctx context.Context, run *tasks.Run, id string, p RemoteConfigurationPatch) (map[string]any, error) {
	intent, err := m.remoteIntent(id)
	if err != nil {
		return nil, err
	}
	if intent != nil {
		return nil, errors.New("a remote configuration operation is pending; verify it without resubmitting")
	}
	item, c, err := m.readRemoteConfiguration(ctx, id)
	if err != nil {
		return nil, err
	}
	canonical, err := canonicalCloudConfig(c.Config)
	if err != nil {
		return nil, err
	}
	if p.Revision != item.Revision || p.Version != *c.Version || p.Digest != archiveDigest(canonical) {
		return nil, config.ErrRevision
	}
	if c.Source != "cloudflare" {
		return nil, errors.New("tunnel configuration is managed locally")
	}
	if _, err := cloudRouting(c.Config); err != nil {
		return nil, errors.New("remote routing contains unsupported matching or service settings; edit it in Cloudflare")
	}
	target, err := mergeCloudRouting(c.Config, p.Routing)
	if err != nil {
		return nil, err
	}
	if archiveDigest(target) == p.Digest {
		return map[string]any{"id": id, "remoteVerified": true, "unchanged": true}, nil
	}
	if m.maintenanceSchemaUpgrade != nil {
		if err := m.maintenanceSchemaUpgrade(); err != nil {
			return nil, err
		}
	}
	intent = &remoteConfigurationIntent{1, id, item.AccountID, p.Digest, target, time.Now().UTC()}
	if run != nil {
		if err := run.Phase("writing_remote_configuration", false); err != nil {
			return nil, err
		}
	}
	if err := m.store.WriteJSON(remoteIntentPath(id), intent); err != nil {
		return nil, err
	}
	_, writeErr := m.accountFor(item.AccountID).WriteTunnelConfiguration(ctx, id, target)
	verifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
	defer cancel()
	result, verifyErr := m.verifyRemoteConfiguration(verifyCtx, id, intent, "")
	if verifyErr != nil {
		result = map[string]any{"id": id, "verifyRequired": true}
		if writeErr != nil {
			return result, tasks.Partial(writeErr, result)
		}
		return result, tasks.Partial(verifyErr, result)
	}
	if result["remoteVerified"] != true {
		return result, tasks.Partial(errors.New("remote configuration outcome is unverified; verify without resubmitting"), result)
	}
	return result, nil
}

func (m *Manager) verifyRemoteConfiguration(ctx context.Context, id string, intent *remoteConfigurationIntent, acceptDigest string) (map[string]any, error) {
	item, c, err := m.readRemoteConfiguration(ctx, id)
	if err != nil {
		return nil, err
	}
	if item.AccountID != intent.AccountID || c.Source != "cloudflare" {
		return nil, ErrInvalidInput
	}
	canonical, err := canonicalCloudConfig(c.Config)
	if err != nil {
		return nil, err
	}
	digest := archiveDigest(canonical)
	target, err := canonicalCloudConfig(intent.Target)
	if err != nil {
		return nil, err
	}
	matches := digest == archiveDigest(target)
	result := map[string]any{"id": id, "digest": digest, "version": *c.Version, "remoteVerified": matches, "verifyRequired": !matches}
	if acceptDigest != "" && acceptDigest != digest {
		return nil, config.ErrRevision
	}
	if matches || acceptDigest == digest {
		if err := m.store.Remove(remoteIntentPath(id)); err != nil {
			return nil, err
		}
		result["verifyRequired"] = false
		result["acceptedCurrent"] = !matches
	}
	return result, nil
}

func (m *Manager) VerifyRemoteConfiguration(ctx context.Context, run *tasks.Run, id, acceptDigest string) (map[string]any, error) {
	unlock := m.tunnelLock(id)
	defer unlock()
	intent, err := m.remoteIntent(id)
	if err != nil {
		return nil, err
	}
	if intent == nil {
		return nil, os.ErrNotExist
	}
	if err := run.Phase("verifying_remote_configuration", true); err != nil {
		return nil, err
	}
	return m.verifyRemoteConfiguration(ctx, id, intent, acceptDigest)
}
