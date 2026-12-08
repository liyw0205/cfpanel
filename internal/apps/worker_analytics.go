package apps

import (
	"context"
	"errors"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

var ErrAnalyticsBusy = errors.New("监控查询繁忙，请稍后刷新")

type workerAnalyticsCache struct {
	account     string
	fingerprint string
	result      cloudflareapi.WorkerAnalytics
	err         error
	after       time.Time
	pending     chan struct{}
}

func (m *Manager) ReadWorkerAnalytics(ctx context.Context, id, name, window string) (cloudflareapi.WorkerAnalytics, error) {
	if !cloudflareapi.ValidWorkerName(name) || cloudflareapi.WorkerAnalyticsRange(window) == 0 {
		return cloudflareapi.WorkerAnalytics{}, ErrInput
	}
	key := id + ":" + name + ":" + window
	for {
		m.mu.Lock()
		profile, credential, _, _, err := m.resolve(id)
		if err == nil && (credential.Token == "" || profile.AccountID == "") {
			err = ErrTokenRequired
		}
		if err != nil {
			m.mu.Unlock()
			return cloudflareapi.WorkerAnalytics{}, err
		}
		fingerprint, now := tokenFingerprint(credential), time.Now().UTC()
		entry := m.analytics[key]
		if entry != nil && entry.pending != nil {
			pending := entry.pending
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return cloudflareapi.WorkerAnalytics{}, ctx.Err()
			case <-pending:
				continue
			}
		}
		if entry != nil && entry.account == profile.AccountID && entry.fingerprint == fingerprint && now.Before(entry.after) {
			result, cachedErr := entry.result, entry.err
			result.Cached = true
			m.mu.Unlock()
			return result, cachedErr
		}
		if now.Before(m.analyticsRetryAfter) || m.analyticsRunning >= 2 {
			m.mu.Unlock()
			return cloudflareapi.WorkerAnalytics{}, ErrAnalyticsBusy
		}
		if m.analytics == nil {
			m.analytics = map[string]*workerAnalyticsCache{}
		}
		if entry == nil && len(m.analytics) >= 128 {
			oldest, oldestTime := "", now.Add(time.Hour)
			for k, cached := range m.analytics {
				if cached.pending == nil && cached.after.Before(oldestTime) {
					oldest, oldestTime = k, cached.after
				}
			}
			if oldest == "" {
				m.mu.Unlock()
				return cloudflareapi.WorkerAnalytics{}, ErrAnalyticsBusy
			}
			delete(m.analytics, oldest)
		}
		entry = &workerAnalyticsCache{account: profile.AccountID, fingerprint: fingerprint, pending: make(chan struct{})}
		m.analytics[key] = entry
		m.analyticsRunning++
		m.mu.Unlock()

		result, readErr := m.Client.ReadWorkerAnalytics(ctx, credential.Token, profile.AccountID, name, window, now)
		m.mu.Lock()
		currentProfile, current, _, _, currentErr := m.resolve(id)
		if currentErr != nil || currentProfile.AccountID != profile.AccountID || tokenFingerprint(current) != fingerprint {
			result, readErr = cloudflareapi.WorkerAnalytics{}, ErrRevision
		}
		entry.result, entry.err, entry.after = result, readErr, time.Now().UTC().Add(time.Minute)
		if readErr == nil {
			entry.result.CheckedAt = time.Now().UTC()
		}
		var apiErr *cloudflareapi.Error
		if errors.As(readErr, &apiErr) && apiErr.Status == 429 {
			m.analyticsRetryAfter = time.Now().UTC().Add(5 * time.Minute)
			entry.after = m.analyticsRetryAfter
		}
		close(entry.pending)
		entry.pending = nil
		m.analyticsRunning--
		if errors.Is(readErr, context.Canceled) || errors.Is(readErr, context.DeadlineExceeded) || errors.Is(readErr, ErrRevision) {
			delete(m.analytics, key)
		}
		result = entry.result
		m.mu.Unlock()
		return result, readErr
	}
}
