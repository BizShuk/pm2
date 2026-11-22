package runtime

import (
	"os"
	"strings"

	"github.com/bizshuk/pm2/model"
)

// targetHostFlag is bound to the root command's persistent --host / -H flag.
var targetHostFlag string

// TargetHostFlagPtr exposes the flag storage for Cobra's StringVarP binding.
func TargetHostFlagPtr() *string {
	return &targetHostFlag
}

// SetTargetHost sets the active target host programmatically (for tests).
func SetTargetHost(host string) {
	targetHostFlag = host
}

// TargetHost returns the effective remote host name, or "" when targeting
// the local daemon ("", "local", or unset).
func TargetHost() string {
	h := strings.TrimSpace(targetHostFlag)
	if h == "" {
		h = strings.TrimSpace(os.Getenv("PM2_HOST"))
	}
	if model.IsLocalTarget(h) {
		return ""
	}
	return h
}

// IsRemoteTarget reports whether the current CLI invocation targets a remote daemon.
func IsRemoteTarget() bool {
	return TargetHost() != ""
}
