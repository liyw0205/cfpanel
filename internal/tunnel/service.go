package tunnel

import (
	"errors"
	"net/url"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/liyw0205/cfpanel/internal/config"
)

func validService(raw string) bool {
	if config.ValidOrigin(raw) {
		return true
	}
	if len(raw) > 2048 || strings.ContainsAny(raw, "\x00\r\n\t") {
		return false
	}
	for _, prefix := range []string{"unix:", "unix+tls:"} {
		if strings.HasPrefix(raw, prefix) {
			path := strings.TrimPrefix(raw, prefix)
			return strings.HasPrefix(path, "/") && filepath.Clean(path) == path && path != "/" && !strings.ContainsAny(path, "?#")
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "tcp" && u.Scheme != "ssh" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	port, err := strconv.Atoi(u.Port())
	return err == nil && port > 0 && port <= 65535
}

func ensureServicePlatform(r Routing) error {
	if runtime.GOOS != "windows" || r.Ingress == nil {
		return nil
	}
	services := []string{r.Ingress.Fallback.Service}
	for _, rule := range r.Ingress.Rules {
		services = append(services, rule.Service)
	}
	for _, service := range services {
		if strings.HasPrefix(service, "unix:") || strings.HasPrefix(service, "unix+tls:") {
			return errors.New("Unix socket origins are not supported on Windows")
		}
	}
	return nil
}
