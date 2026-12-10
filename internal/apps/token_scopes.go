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

type TokenScopeCheck struct {
	Service          string `json:"service"`
	State            string `json:"state"`
	Message          string `json:"message,omitempty"`
	DiscoveryLimited bool   `json:"discoveryLimited,omitempty"`
}

type TokenConfiguration struct {
	Services           []string          `json:"services"`
	Checks             []TokenScopeCheck `json:"checks"`
	Saved              bool              `json:"saved"`
	InvalidToken       bool              `json:"invalidToken"`
	ReadAccessVerified bool              `json:"readAccessVerified"`
}

func tokenScopeCheck(service string, err error) TokenScopeCheck {
	check := TokenScopeCheck{Service: service, State: "verified"}
	if err == nil {
		return check
	}
	check.State, check.Message = "unavailable", err.Error()
	var apiErr *cloudflareapi.Error
	if errors.Is(err, cloudflared.ErrDNSForbidden) || errors.As(err, &apiErr) && apiErr.Status == 403 && !apiErr.InvalidResponse {
		check.State, check.Message = "denied", "缺少此服务或所选账号的读取权限"
		if service == "workers" && apiErr != nil {
			for _, code := range apiErr.Codes {
				if code == 10000 {
					check.Message = "Cloudflare 拒绝了所选账号的 Workers API 访问，请检查 Token 的账号资源范围及 Workers 权限"
					break
				}
			}
		}
	} else if errors.Is(err, cloudflared.ErrDNSUnauthorized) || apiErr != nil && apiErr.Status == 401 && !apiErr.InvalidResponse {
		check.State, check.Message = "invalid", "Token 无效或已失效，请检查后重试"
	}
	return check
}

func (m *Manager) ConfigureGlobalToken(ctx context.Context, id, accountID, token string, revision int64, services []string) (TokenConfiguration, error) {
	result := TokenConfiguration{Services: []string{}, Checks: []TokenScopeCheck{}}
	err := m.configureToken(ctx, id, accountID, token, "workers", revision, services, false, true, &result)
	return result, err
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
	return m.configureToken(ctx, id, accountID, token, service, revision, services, enabled, global, &TokenConfiguration{Services: []string{}, Checks: []TokenScopeCheck{}})
}

func (m *Manager) configureToken(ctx context.Context, id, accountID, token, service string, revision int64, services []string, enabled bool, global bool, result *TokenConfiguration) error {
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
	// Disabling saved scopes is local; newly enabled scopes and replacements
	// require read access. A temporary failure must not shrink the saved scope.
	checked, verified := previous.CheckedAt, previous.VerifiedService
	var unavailable error
	for _, provider := range verify {
		if replaced || global && (previous.AccountID != accountID || !previous.Allows(provider)) {
			limited := false
			if provider == "dns" {
				err = m.Accounts.VerifyDNSAccess(ctx, id, accountID, token)
			} else {
				var discovery cloudflareapi.ApplicationDiscovery
				discovery, err = m.Client.DiscoverApplicationList(ctx, token, accountID, provider)
				limited = discovery.Limited
			}
			if err != nil && !global {
				return err
			}
			check := tokenScopeCheck(provider, err)
			if err == nil && limited {
				check.Message = "已通过兼容脚本列表验证；当前新接口不可用，列表仅包含已部署脚本"
				check.DiscoveryLimited = true
			}
			result.Checks = append(result.Checks, check)
			switch check.State {
			case "denied":
				continue
			case "invalid":
				result.InvalidToken = true
				continue
			case "unavailable":
				unavailable = err
				continue
			}
			checked, verified = time.Now().UTC(), provider
			result.ReadAccessVerified = true
		}
		result.Services = append(result.Services, provider)
	}
	if global {
		if result.InvalidToken {
			return errors.New("Token 无效或已失效，未保存；原有配置保留，请检查 Token 后重试")
		}
		if unavailable != nil {
			return errors.New("部分服务暂时无法验证，未保存；原有配置保留，请稍后重试")
		}
		if len(verify) > 0 && len(result.Services) == 0 {
			return errors.New("所选服务均未通过权限验证，未保存；请检查 Token 的账号及权限后重新勾选")
		}
		services = result.Services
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
	err = m.Accounts.WithProfile(id, func() error {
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
		m.routing = nil
		m.pages = nil
		m.pagesDomains = nil
		m.pagesDeletions = nil
		m.pagesHistory = nil
		m.pagesLogs = nil
		return nil
	})
	result.Saved = err == nil
	return err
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
