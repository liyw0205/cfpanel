package config

import (
	"github.com/liyw0205/cfpanel/internal/store"
	"testing"
)

func TestDefaultsPersistenceAndValidation(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c, err := Load(s)
	if err != nil || c.Server.Address() != "0.0.0.0:19119" {
		t.Fatal(c, err)
	}
	c.Server.Port = 20119
	c.Server.Bind = "192.0.2.10"
	if err := s.WriteJSON("config.json", c); err != nil {
		t.Fatal(err)
	}
	c, err = Load(s)
	if err != nil || c.Server.Address() != "192.0.2.10:20119" {
		t.Fatal("configuration reset", err)
	}
	for _, raw := range []string{"javascript:alert(1)", "http://user:password@localhost", "http://localhost\ninvalid", "http:///missing"} {
		if ValidOrigin(raw) {
			t.Fatal("invalid URL", raw)
		}
	}
	for _, raw := range []string{"http://localhost:80", "https://[::1]:8443/", "http://192.168.1.1:8080"} {
		if !ValidOrigin(raw) {
			t.Fatal("valid URL rejected", raw)
		}
	}
	c.Server.Port = 0
	if c.Validate() == nil {
		t.Fatal("invalid port accepted")
	}
}
