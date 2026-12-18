package hub

import (
	"strings"

	"github.com/nikbogman/homelab/internal/env"
	"github.com/nikbogman/homelab/internal/selfupdate"
)

// EnvConfig is everything the hub program reads from the process environment.
type EnvConfig struct {
	MACAddress string // compute's
	BindHost   string // plain HTTP, for loopback callers; tailnet-only
	Port       string
	ComputeURL string
	RoutesFile string
	TsnetDir   string // tsnet node state, one subdirectory per node
	Hostname   string // hub's own tsnet node: /wake, /settings, path routes
	StateFile  string // auto-wake/suspend switches and autoWoken, across restarts
	Update     selfupdate.Config
	// homelab-jobs, for Stacks with x-jobs. Both empty: no Jobs, routes only.
	JobsURL, JobsToken string
	// StacksDir is hub's folder of the deploys clone (/srv/deploys/hub);
	// empty turns hub's stack sync off.
	StacksDir string
}

// ConfigFromEnv reads the hub's runtime configuration. COMPUTE_MAC_ADDRESS
// and HOSTD_URL have no safe default, so they're required.
func ConfigFromEnv() EnvConfig {
	return EnvConfig{
		MACAddress: env.MustEnv("COMPUTE_MAC_ADDRESS"),
		BindHost:   env.EnvOr("HUB_BIND", "127.0.0.1"),
		Port:       env.EnvOr("HUB_PORT", "5000"),
		ComputeURL: env.MustEnv("COMPUTE_URL"),
		RoutesFile: env.EnvOr("HUB_ROUTES", "/etc/hub/routes.json"),
		TsnetDir:   env.EnvOr("HUB_TSNET_DIR", "/var/lib/hub/tsnet"),
		Hostname:   env.EnvOr("HUB_HOSTNAME", "homelab"),
		StateFile:  env.EnvOr("HUB_STATE_FILE", "/var/lib/hub/state.json"),
		Update:     selfupdate.ConfigFromEnv(),
		JobsURL:    strings.TrimRight(env.EnvOr("HIVE_JOBS_URL", ""), "/"),
		JobsToken:  env.EnvOr("HIVE_JOBS_GATEWAY_TOKEN", ""),
		StacksDir:  env.EnvOr("STACKS_DIR", ""),
	}
}
