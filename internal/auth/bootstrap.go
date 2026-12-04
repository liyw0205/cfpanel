package auth

import (
	"errors"
	"os"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

var ErrSetupCode = errors.New("initialization code is invalid or expired; request a new code locally")

type bootstrap struct {
	Code    string    `json:"code"`
	Expires time.Time `json:"expires"`
}

// This method is only exposed through the local control client, never a browser.
func (m *Manager) SetupCode(renew bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data.Hash != "" {
		return "", ErrConfigured
	}
	var b bootstrap
	err := m.store.ReadJSON("setup.code", &b)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if !renew && len(b.Code) == 64 && m.now().Before(b.Expires) {
		return b.Code, nil
	}
	b = bootstrap{Code: store.Secret(), Expires: m.now().Add(30 * time.Minute)}
	if err := m.store.WriteJSON("setup.code", b); err != nil {
		return "", err
	}
	return b.Code, nil
}

func (m *Manager) SetupWithCode(token, confirm, code, peer string) (string, Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data.Hash != "" {
		return "", Session{}, ErrConfigured
	}
	if err := m.throttle(peer); err != nil {
		return "", Session{}, err
	}
	var b bootstrap
	if err := m.store.ReadJSON("setup.code", &b); err != nil {
		return "", Session{}, ErrSetupCode
	}
	if len(code) != 64 || !equal(digest(code), digest(b.Code)) || !m.now().Before(b.Expires) {
		if err := m.failure(peer); !errors.Is(err, ErrUnauthorized) {
			return "", Session{}, err
		}
		return "", Session{}, ErrSetupCode
	}
	key, session, err := m.setupLocked(token, confirm, peer)
	if err == nil {
		// A stale code cannot authorize setup after Hash is persisted, even if cleanup fails.
		_ = m.store.Remove("setup.code")
	}
	return key, session, err
}
