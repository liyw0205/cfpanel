package apps

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
	"github.com/liyw0205/cfpanel/internal/cloudflared"
)

type TokenStatus struct {
	Configured        bool   `json:"configured"`
	Saved             bool   `json:"saved"`
	Enabled           bool   `json:"enabled"`
	Source            string `json:"source"`
	Revision          int64  `json:"revision"`
	EffectiveRevision int64  `json:"effectiveRevision"`
}

func (m *Manager) serviceCredential(id, service string) (cloudflared.AccountProfile, Credential, string, error) {
	if !cloudflareapi.ValidProvider(service) {
		return cloudflared.AccountProfile{}, Credential{}, "", ErrInput
	}
	profile, ok := m.Accounts.Profile(id)
	account := m.Accounts.Account(id)
	if !ok || account == nil {
		return profile, Credential{}, "", os.ErrNotExist
	}
	path := account.Root + "/" + service + "-token.json"
	data, err := m.Store.Read(path, 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		_, credential, _, err := m.credential(id)
		return profile, credential, path, err
	}
	if err != nil {
		return profile, Credential{}, path, err
	}
	credential, err := cloudflareapi.ParseToken(data)
	if err == nil && credential.AccountID != profile.AccountID {
		err = ErrInput
	}
	return profile, credential, path, err
}

func (m *Manager) serviceStatus(id, service string) (TokenStatus, error) {
	_, local, _, err := m.serviceCredential(id, service)
	if err != nil {
		return TokenStatus{}, err
	}
	_, effective, source, _, err := m.resolveFor(id, service)
	return TokenStatus{Configured: effective.Token != "", Saved: local.Token != "", Enabled: local.Active(), Source: source, Revision: local.Revision, EffectiveRevision: effective.Revision}, err
}

func (m *Manager) ConfigureToken(ctx context.Context, id, accountID, token, service string, revision int64, services []string, enabled bool, global bool) error {
	accountID, token = strings.ToLower(strings.TrimSpace(accountID)), strings.TrimSpace(token)
	if !cloudflareapi.ValidAccountID(accountID) || revision < 0 || revision >= 1<<52-1 || !global && !cloudflareapi.ValidProvider(service) || global && (!cloudflareapi.ValidTokenServices(services) || token != "" && len(services) == 0) || token != "" && !cloudflareapi.ValidToken(token) {
		return ErrInput
	}
	if err := m.Accounts.CanBind(id, accountID); err != nil {
		return err
	}
	var previous Credential
	var path string
	var err error
	if global {
		previous, err = cloudflareapi.ReadGlobalToken(m.Store)
		path = cloudflareapi.GlobalTokenPath
	} else {
		_, previous, path, err = m.serviceCredential(id, service)
	}
	if err != nil {
		return err
	}
	if previous.Revision != revision {
		return ErrRevision
	}
	replaced := token != ""
	if !replaced {
		token = previous.Token
	}
	if token == "" {
		return ErrTokenRequired
	}
	verify := []string{service}
	if global {
		verify = services
	}
	// Scope selection controls use, not Cloudflare permissions. Verify only on
	// replacement; switching a saved credential never clears it or contacts CF.
	checked, verified := previous.CheckedAt, previous.VerifiedService
	if replaced {
		for _, provider := range verify {
			if provider == "dns" {
				err = m.Accounts.VerifyDNSAccess(ctx, id, accountID, token)
			} else {
				_, err = m.Client.ListApplications(ctx, token, accountID, provider)
			}
			if err != nil {
				return err
			}
		}
		checked, verified = time.Now().UTC(), verify[0]
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if global && m.BeforeGlobalWrite != nil {
		if err := m.BeforeGlobalWrite(); err != nil {
			return err
		}
	}
	return m.Accounts.WithProfile(id, func() error {
		var current Credential
		var err error
		if global {
			current, err = cloudflareapi.ReadGlobalToken(m.Store)
		} else {
			_, current, _, err = m.serviceCredential(id, service)
		}
		if err != nil {
			return err
		}
		if current.Revision != revision || current.Token != previous.Token {
			return ErrRevision
		}
		if err := m.Accounts.CanBind(id, accountID); err != nil {
			return err
		}
		if m.BeforeTokenWrite != nil {
			if err := m.BeforeTokenWrite(); err != nil {
				return err
			}
		}
		if m.BeforeWrite != nil {
			if err := m.BeforeWrite(); err != nil {
				return err
			}
		}
		if err := m.Accounts.SetIdentity(id, accountID); err != nil {
			return err
		}
		credential := Credential{Schema: 2, AccountID: accountID, Token: token, Revision: revision + 1, VerifiedService: verified, CheckedAt: checked}
		if global {
			credential.Services = &services
		} else {
			credential.Enabled = &enabled
		}
		if err := m.Store.WriteJSON(path, credential); err != nil {
			return err
		}
		m.cache = map[string]Snapshot{}
		m.workers = map[string]WorkerSnapshot{}
		m.pages = nil
		m.pagesDomains = nil
		m.pagesDeletions = nil
		m.pagesHistory = nil
		m.pagesLogs = nil
		return nil
	})
}

func (m *Manager) ClearService(id, service string, revision int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Accounts.WithProfile(id, func() error {
		_, credential, path, err := m.serviceCredential(id, service)
		if err != nil {
			return err
		}
		if credential.Revision != revision {
			return ErrRevision
		}
		if m.BeforeTokenWrite != nil {
			if err := m.BeforeTokenWrite(); err != nil {
				return err
			}
		}
		credential.Schema = 2
		credential.Token, credential.VerifiedService, credential.CheckedAt = "", "", time.Time{}
		enabled := false
		credential.Enabled = &enabled
		credential.Revision++
		if err := m.Store.WriteJSON(path, credential); err != nil {
			return err
		}
		m.clearCacheLocked(id)
		return nil
	})
}

func (m *Manager) pagesCredential(id string) (cloudflared.AccountProfile, Credential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	profile, credential, _, _, err := m.resolveFor(id, "pages")
	if err == nil && (credential.Token == "" || profile.AccountID == "") {
		err = ErrTokenRequired
	}
	return profile, credential, err
}
