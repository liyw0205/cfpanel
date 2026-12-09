package cloudflared

import "time"

const dnsCacheMaxAge = 5 * time.Minute
const dnsManualRefreshMaxAge = 15 * time.Second

func dnsRefreshMaxAge(automatic bool) time.Duration {
	if automatic {
		return dnsCacheMaxAge
	}
	return dnsManualRefreshMaxAge
}

func (a *Account) dnsRateDelay(authorization string) time.Duration {
	a.dnsRateMu.Lock()
	defer a.dnsRateMu.Unlock()
	return max(0, time.Until(a.dnsRates[tokenFingerprint(authorization)]))
}

func (a *Account) rememberDNSRateLimit(authorization string, delay time.Duration) {
	a.dnsRateMu.Lock()
	defer a.dnsRateMu.Unlock()
	if a.dnsRates == nil {
		a.dnsRates = make(map[string]time.Time)
	}
	for key, until := range a.dnsRates {
		if !until.After(time.Now()) {
			delete(a.dnsRates, key)
		}
	}
	key, until := tokenFingerprint(authorization), time.Now().Add(delay)
	if until.After(a.dnsRates[key]) {
		a.dnsRates[key] = until
	}
	if len(a.dnsRates) > 16 {
		oldest := key
		for candidate, until := range a.dnsRates {
			if until.Before(a.dnsRates[oldest]) {
				oldest = candidate
			}
		}
		delete(a.dnsRates, oldest)
	}
}
