package tunnel

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"

	"github.com/liyw0205/cfpanel/internal/store"
)

const caLimit = 16 << 10

func normalizeCA(value string) (string, error) {
	if len(value) > caLimit {
		return "", ErrInvalidInput
	}
	data, result := []byte(strings.TrimSpace(value)), []byte{}
	for len(bytes.TrimSpace(data)) > 0 {
		data = bytes.TrimSpace(data)
		if !bytes.HasPrefix(data, []byte("-----BEGIN CERTIFICATE-----")) {
			return "", ErrInvalidInput
		}
		block, rest := pem.Decode(data)
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 {
			return "", ErrInvalidInput
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return "", ErrInvalidInput
		}
		result = append(result, pem.EncodeToMemory(block)...)
		data = rest
	}
	if len(result) == 0 || len(result) > caLimit {
		return "", ErrInvalidInput
	}
	return string(result), nil
}

func caPath(credentials, value string) string {
	digest := sha256.Sum256([]byte(value))
	return filepath.Join(filepath.Dir(credentials), "ca-"+hex.EncodeToString(digest[:])+".pem")
}

func wireOrigin(o *OriginRequest, credentials string) *OriginRequest {
	if o == nil {
		return nil
	}
	copy := *o
	if copy.CAPEM != nil {
		path := ""
		if *copy.CAPEM != "" {
			path = caPath(credentials, *copy.CAPEM)
		}
		copy.CAPool, copy.CAPEM = &path, nil
	}
	return &copy
}

func readWireOrigin(o *OriginRequest, credentials string) error {
	if o == nil {
		return nil
	}
	if o.CAPEM != nil {
		return ErrInvalidInput
	}
	if o.CAPool == nil {
		return nil
	}
	value := ""
	if *o.CAPool != "" {
		path := *o.CAPool
		if filepath.Dir(path) != filepath.Dir(credentials) || !filepath.IsAbs(path) {
			return ErrInvalidInput
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > caLimit {
			return ErrInvalidInput
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return ErrInvalidInput
		}
		value, err = normalizeCA(string(data))
		if err != nil || path != caPath(credentials, value) {
			return ErrInvalidInput
		}
	}
	o.CAPEM, o.CAPool = &value, nil
	return nil
}

func prepareCA(s *store.Store, id string, r Routing) error {
	credentials := s.Path(filepath.Join("tunnels", id, "credentials.json"))
	return prepareCAAt(s, credentials, r)
}

func prepareCAAt(s *store.Store, credentials string, r Routing) error {
	options := []*OriginRequest{r.OriginRequest}
	if r.Ingress != nil {
		options = append(options, r.Ingress.Fallback.OriginRequest)
		for _, rule := range r.Ingress.Rules {
			options = append(options, rule.OriginRequest)
		}
	}
	for _, o := range options {
		if o == nil || o.CAPEM == nil || *o.CAPEM == "" {
			continue
		}
		name, err := filepath.Rel(s.Dir, caPath(credentials, *o.CAPEM))
		if err != nil {
			return err
		}
		if err := s.Write(name, []byte(*o.CAPEM)); err != nil {
			return err
		}
	}
	return nil
}

func requiresMaintenanceSchema(r Routing) bool {
	options := []*OriginRequest{r.OriginRequest}
	if r.ConfigMode == RoutingRemote {
		return true
	}
	if r.Ingress != nil {
		options = append(options, r.Ingress.Fallback.OriginRequest)
		for _, rule := range r.Ingress.Rules {
			if !strings.HasPrefix(rule.Service, "http://") && !strings.HasPrefix(rule.Service, "https://") {
				return true
			}
			options = append(options, rule.OriginRequest)
		}
		if !strings.HasPrefix(r.Ingress.Fallback.Service, "http") {
			return true
		}
	}
	for _, o := range options {
		if o != nil && o.CAPEM != nil {
			return true
		}
	}
	return false
}

func RequiresMaintenanceSchema(r Routing) bool { return requiresMaintenanceSchema(r) }
