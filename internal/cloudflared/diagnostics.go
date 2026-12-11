package cloudflared

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const diagnosticLimit = 4096

type CommandError struct {
	Reason     string
	Diagnostic string
}

func (e *CommandError) Error() string {
	message := ErrCommand.Error() + " (" + e.Reason + ")"
	if e.Diagnostic != "" {
		message += "\n" + e.Diagnostic
	}
	return message
}

func (e *CommandError) Unwrap() error { return ErrCommand }

var diagnosticFields = regexp.MustCompile(`(?i)("?(?:api[_-]?token|tunnel[_-]?secret|authorization|token|secret|password)"?\s*[:=]\s*)(?:"[^"\r\n]*"|'[^'\r\n]*'|[^\r\n,}]+)`)
var diagnosticBearer = regexp.MustCompile(`(?i)\bBearer\s+[^\s"',}]+`)
var diagnosticToken = regexp.MustCompile(`[A-Za-z0-9_+/=-]{32,}`)
var diagnosticLogin = regexp.MustCompile(`https://(?:dash\.cloudflare\.com/argotunnel|login\.cloudflareaccess\.org)[^\s"<>]*`)
var diagnosticPEM = regexp.MustCompile(`(?s)-----BEGIN [^-]+-----.*?-----END [^-]+-----`)
var diagnosticANSI = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]")

func diagnosticSecrets(args []string) []string {
	var secrets []string
	for i := 0; i < len(args); i++ {
		key, value, inline := strings.Cut(args[i], "=")
		if !inline && i+1 < len(args) {
			value = args[i+1]
		}
		if key == "--token" && value != "" {
			secrets = append(secrets, value)
		}
		if (key != "--origincert" && key != "--credentials-file" && key != "--token-file") || !filepath.IsAbs(value) {
			continue
		}
		info, err := os.Stat(value)
		if err != nil || !info.Mode().IsRegular() || info.Size() > CredentialLimit {
			continue
		}
		file, err := os.Open(value)
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(file, CredentialLimit+1))
		_ = file.Close()
		if err != nil || len(data) > CredentialLimit {
			continue
		}
		if cert, err := ParseOriginCert(data); err == nil {
			secrets = append(secrets, cert.APIToken)
		}
		if credential, err := ParseTunnelCredentials(data, ""); err == nil {
			secrets = append(secrets, credential.TunnelSecret)
		}
		if key == "--token-file" {
			secrets = append(secrets, strings.TrimSpace(string(data)))
		}
	}
	return secrets
}

func sanitizeDiagnostic(raw string, secrets []string) string {
	raw = diagnosticANSI.ReplaceAllString(raw, "")
	raw = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, strings.ToValidUTF8(raw, ""))
	for _, secret := range secrets {
		if secret != "" {
			raw = strings.ReplaceAll(raw, secret, "[redacted]")
		}
	}
	raw = diagnosticPEM.ReplaceAllString(raw, "[credential redacted]")
	raw = diagnosticLogin.ReplaceAllString(raw, "[authorization URL redacted]")
	raw = diagnosticFields.ReplaceAllString(raw, "${1}[redacted]")
	raw = diagnosticBearer.ReplaceAllString(raw, "Bearer [redacted]")
	raw = diagnosticToken.ReplaceAllString(raw, "[redacted]")
	raw = strings.TrimSpace(raw)
	if len(raw) > diagnosticLimit {
		raw = raw[:diagnosticLimit-len("\n[truncated]")]
		for !utf8.ValidString(raw) {
			raw = raw[:len(raw)-1]
		}
		raw += "\n[truncated]"
	}
	return raw
}

func commandFailure(stderr string, args []string) error {
	diagnostic := sanitizeDiagnostic(stderr, diagnosticSecrets(args))
	reason := "command"
	lower := strings.ToLower(diagnostic)
	switch {
	case strings.Contains(lower, "429"), strings.Contains(lower, "rate limit"), strings.Contains(lower, "too many requests"):
		reason = "rate_limit"
	case strings.Contains(lower, "already exists"), strings.Contains(lower, "already points"), strings.Contains(lower, "conflict"):
		reason = "conflict"
	case strings.Contains(lower, "10000"), strings.Contains(lower, "403"), strings.Contains(lower, "401"), strings.Contains(lower, "unauthorized"), strings.Contains(lower, "forbidden"), strings.Contains(lower, "permission"), strings.Contains(lower, "authentication"):
		reason = "permission"
	case strings.Contains(lower, "timeout"), strings.Contains(lower, "timed out"), strings.Contains(lower, "dial tcp"), strings.Contains(lower, "no such host"), strings.Contains(lower, "network is unreachable"), strings.Contains(lower, "connection refused"), strings.Contains(lower, "connection reset"):
		reason = "network"
	}
	return &CommandError{Reason: reason, Diagnostic: diagnostic}
}
