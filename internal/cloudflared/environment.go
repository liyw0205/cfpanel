package cloudflared

import (
	"os"
	"runtime"
)

func CommandEnvironment(home string) []string {
	env := []string{"HOME=" + home}
	for _, key := range []string{"PATH", "LANG", "TZ", "USER", "TMPDIR", "PREFIX", "LD_LIBRARY_PATH"} {
		if value := os.Getenv(key); value != "" {
			env = append(env, key+"="+value)
		}
	}
	if runtime.GOOS == "windows" {
		env = append(env, "USERPROFILE="+home)
		for _, key := range []string{"SYSTEMROOT", "WINDIR", "TEMP", "TMP"} {
			if value := os.Getenv(key); value != "" {
				env = append(env, key+"="+value)
			}
		}
	}
	return env
}
