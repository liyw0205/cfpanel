package cloudflared

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

var (
	ErrCommand            = errors.New("cloudflared command failed; verify account permissions and CLI compatibility")
	ErrNotAuthorized      = errors.New("Cloudflare authorization is missing or invalid")
	ErrInvalidCredentials = errors.New("invalid Cloudflare certificate or tunnel credentials")
	ErrUnavailable        = errors.New("a usable cloudflared binary is required")
)

type ExecuteFunc func(ctx context.Context, binary, home string, args []string, line func(string)) ([]byte, error)

type outputStream struct {
	buffer  bytes.Buffer
	pending []byte
	line    func(string)
}

func (s *outputStream) Write(p []byte) (int, error) {
	if s.buffer.Len()+len(p) > 1<<20 {
		return 0, errors.New("cloudflared output exceeds limit")
	}
	s.buffer.Write(p)
	if s.line != nil {
		s.pending = append(s.pending, p...)
		for {
			i := bytes.IndexByte(s.pending, '\n')
			if i < 0 {
				break
			}
			s.line(string(s.pending[:i]))
			s.pending = s.pending[i+1:]
		}
		if len(s.pending) > 64<<10 {
			return 0, errors.New("cloudflared output line exceeds limit")
		}
	}
	return len(p), nil
}
func (s *outputStream) flush() {
	if s.line != nil && len(s.pending) > 0 {
		s.line(string(s.pending))
		s.pending = nil
	}
}

func Execute(ctx context.Context, binary, home string, args []string, line func(string)) ([]byte, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = []string{"HOME=" + home}
	for _, key := range []string{"PATH", "LANG", "TZ", "TMPDIR", "USER"} {
		if value := os.Getenv(key); value != "" {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.Dir = home
	out, stderr := &outputStream{line: line}, &outputStream{line: line}
	cmd.Stdout = out
	cmd.Stderr = stderr
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	out.flush()
	stderr.flush()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, ErrCommand
	}
	return out.buffer.Bytes(), nil
}

func (a *Account) command(ctx context.Context, cert string, args ...string) ([]byte, error) {
	if !a.Binary.Status(ctx).Usable {
		return nil, ErrUnavailable
	}
	home, err := a.Store.Mkdir("cloudflare/home")
	if err != nil {
		return nil, err
	}
	if err := a.Store.Write("cloudflare/home/empty.yml", []byte("{}\n")); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	argv := []string{"--no-autoupdate", "tunnel", "--config", a.Store.Path("cloudflare/home/empty.yml"), "--origincert", cert}
	argv = append(argv, args...)
	return a.Execute(ctx, a.Binary.Binary(), home, argv, nil)
}

func safeCLIName(raw string) bool {
	return raw != "" && len(raw) <= 256 && !strings.ContainsAny(raw, "\r\n\x00")
}
