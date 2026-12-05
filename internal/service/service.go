package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/liyw0205/cfpanel/internal/store"
)

type Instance struct {
	Address       string `json:"address"`
	ListenAddress string `json:"listenAddress,omitempty"`
	ID            string `json:"id"`
	PID           int    `json:"pid"`
}
type Client struct {
	Dir      string
	Instance Instance
	key      string
	http     *http.Client
}

func Connect(dir string) (*Client, error) {
	var inst Instance
	b, err := os.ReadFile(filepath.Join(dir, "instance.json"))
	if err != nil {
		return nil, errors.New("service is not running")
	}
	if err = json.Unmarshal(b, &inst); err != nil {
		return nil, errors.New("invalid instance record")
	}
	host, port, err := net.SplitHostPort(inst.Address)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() || port == "" || len(inst.ID) != 64 {
		return nil, errors.New("invalid local control address")
	}
	key, err := os.ReadFile(filepath.Join(dir, "control.key"))
	if err != nil {
		return nil, err
	}
	c := &Client{Dir: dir, Instance: inst, key: string(key), http: &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	status, err := c.Request("GET", "/api/status", nil)
	if err != nil {
		return nil, errors.New("service is not running or is not reachable")
	}
	var v struct {
		InstanceID string `json:"instanceId"`
	}
	if json.Unmarshal(status, &v) != nil || v.InstanceID != inst.ID {
		return nil, errors.New("instance identity mismatch")
	}
	return c, nil
}
func (c *Client) Request(method, path string, body any) ([]byte, error) {
	return c.RequestContext(context.Background(), method, path, body)
}

func (c *Client) RequestContext(ctx context.Context, method, path string, body any) ([]byte, error) {
	var payload io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+c.Instance.Address+path, payload)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-CFPanel-Control", c.key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := *c.http
	if strings.HasSuffix(path, "/generate") || strings.HasSuffix(path, "/refresh") || strings.HasPrefix(path, "/api/update?") {
		client.Timeout = 5 * time.Minute
	}
	if path == "/api/update/sources/test" {
		client.Timeout = 12 * time.Second
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, (32<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 32<<20 {
		return nil, errors.New("service response exceeds size limit")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var v struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &v) == nil && v.Error.Message != "" {
			return nil, errors.New(v.Error.Message)
		}
		return nil, fmt.Errorf("service returned HTTP %d", resp.StatusCode)
	}
	return data, nil
}
func Start(dir string) (*Client, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return StartExecutable(dir, executable)
}

func Detach(cmd *exec.Cmd) { detach(cmd) }

// Remove the record while the caller still owns the directory lock.
func RemoveInstance(dir string) error {
	var err error
	for n := 0; n < 50; n++ {
		err = os.Remove(filepath.Join(dir, "instance.json"))
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("remove instance record: %w", err)
}

func StartExecutable(dir, executable string) (*Client, error) {
	if c, err := Connect(dir); err == nil {
		return c, nil
	}
	if managed, err := NewPanelSystemd(dir).control(context.Background(), executable, "start"); managed {
		if err != nil {
			return nil, err
		}
		for n := 0; n < 100; n++ {
			if c, err := Connect(dir); err == nil {
				return c, nil
			}
			time.Sleep(100 * time.Millisecond)
		}
		return nil, errors.New("systemd panel readiness timed out; inspect journalctl for cfpanel.service")
	}
	preflight, err := store.Open(dir)
	if err != nil {
		return nil, err
	}
	dir = preflight.Dir
	if _, err := preflight.Mkdir("logs"); err != nil {
		preflight.Close()
		return nil, err
	}
	if err := preflight.Close(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0700); err != nil {
		return nil, err
	}
	logPath := filepath.Join(dir, "logs", "server.log")
	if info, err := os.Lstat(logPath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("service log must not be a symbolic link")
	}
	if info, statErr := os.Stat(logPath); statErr == nil && info.Size() > 10<<20 {
		old := logPath + ".1"
		_ = os.Remove(old)
		if err := os.Rename(logPath, old); err != nil {
			return nil, err
		}
	} else if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		return nil, statErr
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Chmod(0600); err != nil {
		f.Close()
		return nil, err
	}
	defer f.Close()
	cmd := exec.Command(executable, "--data-dir", dir, "serve")
	cmd.Dir = filepath.Dir(dir)
	cmd.Stdin = nil
	cmd.Stdout = f
	cmd.Stderr = f
	detach(cmd)
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			if c, connectErr := Connect(dir); connectErr == nil {
				return c, nil
			}
			return nil, fmt.Errorf("service exited before ready: %v; see %s", err, filepath.Join(dir, "logs", "server.log"))
		case <-deadline.C:
			_ = cmd.Process.Kill()
			<-done
			return nil, fmt.Errorf("service readiness timed out; see %s", filepath.Join(dir, "logs", "server.log"))
		case <-ticker.C:
			if c, err := Connect(dir); err == nil {
				return c, nil
			}
		}
	}
}
func Stop(dir string) error {
	managed, err := NewPanelSystemd(dir).control(context.Background(), "", "stop")
	if err != nil {
		return err
	}
	if !managed {
		c, err := Connect(dir)
		if err != nil {
			return err
		}
		defer c.http.CloseIdleConnections()
		if _, err = c.Request("POST", "/api/control/shutdown", nil); err != nil {
			return err
		}
	}
	for n := 0; n < 100; n++ {
		if _, statErr := os.Stat(filepath.Join(dir, "instance.json")); errors.Is(statErr, fs.ErrNotExist) {
			// The instance record is removed before the service releases its data lock.
			probe, lockErr := store.Open(dir)
			if lockErr == nil {
				return probe.Close()
			}
			if !errors.Is(lockErr, store.ErrLocked) {
				return lockErr
			}
		} else if statErr != nil {
			return statErr
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("service did not stop within 10 seconds")
}
