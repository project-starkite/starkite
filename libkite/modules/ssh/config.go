package ssh

import (
	"fmt"
	"strings"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
	"github.com/project-starkite/starkite/libkite/fleet"
)

// AuthConfig holds SSH authentication credentials.
type AuthConfig struct {
	User       string
	Key        string
	Passphrase string
	Password   string
	UseAgent   bool
	Prompt     bool
}

type authConfig = AuthConfig

// JumpConfig specifies SSH bastion configuration.
type JumpConfig struct {
	Host           string
	Port           int
	User           string
	Key            string
	Passphrase     string
	Password       string
	UseAgent       bool
	Prompt         bool
	HostKeyCheck   bool
	KnownHostsFile string
}

type jumpConfig = JumpConfig

// ParseAuthDict parses a Starlark dictionary into an AuthConfig.
func ParseAuthDict(d *starlark.Dict) (AuthConfig, error) {
	cfg := AuthConfig{
		User: defaultUser(),
	}
	if d == nil {
		return cfg, nil
	}
	for _, item := range d.Items() {
		k, ok := starlark.AsString(item[0])
		if !ok {
			return cfg, fmt.Errorf("auth: key must be a string, got %s", item[0].Type())
		}
		switch k {
		case "user":
			if s, ok := starlark.AsString(item[1]); ok {
				cfg.User = s
			} else {
				return cfg, fmt.Errorf("auth.user must be a string, got %s", item[1].Type())
			}
		case "key":
			if s, ok := starlark.AsString(item[1]); ok {
				cfg.Key = s
			} else {
				return cfg, fmt.Errorf("auth.key must be a string, got %s", item[1].Type())
			}
		case "passphrase":
			if s, ok := starlark.AsString(item[1]); ok {
				cfg.Passphrase = s
			} else {
				return cfg, fmt.Errorf("auth.passphrase must be a string, got %s", item[1].Type())
			}
		case "password":
			if s, ok := starlark.AsString(item[1]); ok {
				cfg.Password = s
			} else {
				return cfg, fmt.Errorf("auth.password must be a string, got %s", item[1].Type())
			}
		case "use_agent":
			if b, ok := item[1].(starlark.Bool); ok {
				cfg.UseAgent = bool(b)
			} else {
				return cfg, fmt.Errorf("auth.use_agent must be a bool, got %s", item[1].Type())
			}
		case "prompt":
			if b, ok := item[1].(starlark.Bool); ok {
				cfg.Prompt = bool(b)
			} else {
				return cfg, fmt.Errorf("auth.prompt must be a bool, got %s", item[1].Type())
			}
		default:
			return cfg, fmt.Errorf("auth: unexpected field %q (allowed: user, key, passphrase, password, use_agent, prompt)", k)
		}
	}
	return cfg, nil
}

var parseAuthDict = ParseAuthDict

// ParseJumpDict parses a Starlark dictionary into a JumpConfig.
// If targetAuth is provided, its credentials are used as fallbacks for unspecified jump fields.
func ParseJumpDict(d *starlark.Dict, targetAuth ...AuthConfig) (JumpConfig, error) {
	var auth AuthConfig
	if len(targetAuth) > 0 {
		auth = targetAuth[0]
	}
	user := auth.User
	if user == "" {
		user = defaultUser()
	}
	cfg := JumpConfig{
		Port:         22,
		User:         user,
		Key:          auth.Key,
		Passphrase:   auth.Passphrase,
		Password:     auth.Password,
		UseAgent:     auth.UseAgent,
		Prompt:       auth.Prompt,
		HostKeyCheck: true,
	}
	if d == nil {
		return cfg, nil
	}
	for _, item := range d.Items() {
		k, ok := starlark.AsString(item[0])
		if !ok {
			return cfg, fmt.Errorf("jump: key must be a string, got %s", item[0].Type())
		}
		switch k {
		case "host":
			if s, ok := starlark.AsString(item[1]); ok {
				cfg.Host = s
			} else {
				return cfg, fmt.Errorf("jump.host must be a string, got %s", item[1].Type())
			}
		case "port":
			var p int
			if err := startype.Starlark(item[1]).Go(&p); err == nil && p > 0 {
				cfg.Port = p
			} else {
				return cfg, fmt.Errorf("jump.port must be a positive integer, got %v", item[1])
			}
		case "user":
			if s, ok := starlark.AsString(item[1]); ok {
				cfg.User = s
			} else {
				return cfg, fmt.Errorf("jump.user must be a string, got %s", item[1].Type())
			}
		case "key":
			if s, ok := starlark.AsString(item[1]); ok {
				cfg.Key = s
			} else {
				return cfg, fmt.Errorf("jump.key must be a string, got %s", item[1].Type())
			}
		case "passphrase":
			if s, ok := starlark.AsString(item[1]); ok {
				cfg.Passphrase = s
			} else {
				return cfg, fmt.Errorf("jump.passphrase must be a string, got %s", item[1].Type())
			}
		case "password":
			if s, ok := starlark.AsString(item[1]); ok {
				cfg.Password = s
			} else {
				return cfg, fmt.Errorf("jump.password must be a string, got %s", item[1].Type())
			}
		case "use_agent":
			if b, ok := item[1].(starlark.Bool); ok {
				cfg.UseAgent = bool(b)
			} else {
				return cfg, fmt.Errorf("jump.use_agent must be a bool, got %s", item[1].Type())
			}
		case "prompt":
			if b, ok := item[1].(starlark.Bool); ok {
				cfg.Prompt = bool(b)
			} else {
				return cfg, fmt.Errorf("jump.prompt must be a bool, got %s", item[1].Type())
			}
		case "host_key_check":
			if b, ok := item[1].(starlark.Bool); ok {
				cfg.HostKeyCheck = bool(b)
			} else {
				return cfg, fmt.Errorf("jump.host_key_check must be a bool, got %s", item[1].Type())
			}
		case "known_hosts_file":
			if s, ok := starlark.AsString(item[1]); ok {
				cfg.KnownHostsFile = s
			} else {
				return cfg, fmt.Errorf("jump.known_hosts_file must be a string, got %s", item[1].Type())
			}
		default:
			return cfg, fmt.Errorf("jump: unexpected field %q (allowed: host, port, user, key, passphrase, password, use_agent, prompt, host_key_check, known_hosts_file)", k)
		}
	}
	if cfg.Host == "" {
		return cfg, fmt.Errorf("jump: 'host' is required in jump configuration")
	}
	return cfg, nil
}

var parseJumpDict = ParseJumpDict

func coerceSSHDict(fnName, param string, v starlark.Value) (*starlark.Dict, error) {
	if v == nil || v == starlark.None {
		return nil, nil
	}
	d, ok, err := libkite.ValueToDict(v)
	if err != nil {
		return nil, fmt.Errorf("%s: %s: %w", fnName, param, err)
	}
	if !ok {
		return nil, fmt.Errorf("%s: '%s' must be a dict or struct, got %s", fnName, param, v.Type())
	}
	return d, nil
}

// parseSSHHosts parses a Starlark string, list, or tuple into a slice of host strings.
func parseSSHHosts(caller string, raw starlark.Value, trim bool) ([]string, error) {
	if raw == nil || raw == starlark.None {
		return nil, nil
	}
	var hosts []string
	appendItem := func(val starlark.Value) error {
		s, ok := starlark.AsString(val)
		if !ok {
			return fmt.Errorf("%s: 'hosts' elements must be strings, got %s", caller, val.Type())
		}
		if trim {
			s = strings.TrimSpace(s)
			if s == "" {
				return nil
			}
		}
		hosts = append(hosts, s)
		return nil
	}
	switch h := raw.(type) {
	case *starlark.List:
		for i := range h.Len() {
			if err := appendItem(h.Index(i)); err != nil {
				return nil, err
			}
		}
	case starlark.Tuple:
		for _, elem := range h {
			if err := appendItem(elem); err != nil {
				return nil, err
			}
		}
	case starlark.String:
		s := string(h)
		if trim {
			s = strings.TrimSpace(s)
			if s == "" {
				return nil, nil
			}
		}
		hosts = append(hosts, s)
	default:
		return nil, fmt.Errorf("%s: 'hosts' must be a string or list of strings, got %s", caller, raw.Type())
	}
	return hosts, nil
}

// parseSSHEnvDict parses an env dict into map[string]string, validating string keys and values.
func parseSSHEnvDict(caller string, d *starlark.Dict, validateVarNames bool) (map[string]string, error) {
	env := make(map[string]string, d.Len())
	for _, item := range d.Items() {
		k, ok := starlark.AsString(item[0])
		if !ok {
			return nil, fmt.Errorf("%s: env key must be a string, got %s", caller, item[0].Type())
		}
		v, ok := starlark.AsString(item[1])
		if !ok {
			return nil, fmt.Errorf("%s: env value for %q must be a string, got %s", caller, k, item[1].Type())
		}
		if validateVarNames && !isValidSSHVarName(k) {
			return nil, fmt.Errorf("%s: invalid env variable name %q", caller, k)
		}
		env[k] = v
	}
	return env, nil
}

// sshConfig creates a configured SSH client.
// Usage: ssh.config(hosts=["host1", "host2"], auth={"user": "root", "key": "/path/to/key"}, jump={"host": "bastion"})
func (m *Module) sshConfig(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	client := &SSHClient{
		thread:            thread,
		dryRun:            m.config != nil && m.config.DryRun,
		debug:             m.config != nil && m.config.Debug,
		port:              22,
		timeout:           30 * time.Second,
		maxRetries:        3,
		execPolicy:        "concurrent",
		hostKeyCheck:      true,
		jumpHostKeyCheck:  true,
		keepAliveInterval: 30 * time.Second,
		keepAliveMax:      3,
	}

	// Extract fleet, hosts shortcut, auth dict, jump dict, and env dict manually
	var rawFleet starlark.Value
	var rawHosts starlark.Value
	var rawAuth *starlark.Dict
	var rawJump *starlark.Dict
	var defaultEnv *starlark.Dict
	filteredKwargs := make([]starlark.Tuple, 0, len(kwargs))
	for _, kv := range kwargs {
		key := string(kv[0].(starlark.String))
		switch key {
		case "fleet":
			rawFleet = kv[1]
		case "hosts":
			rawHosts = kv[1]
		case "auth":
			d, err := coerceSSHDict("ssh.config", "auth", kv[1])
			if err != nil {
				return nil, err
			}
			rawAuth = d
		case "jump":
			d, err := coerceSSHDict("ssh.config", "jump", kv[1])
			if err != nil {
				return nil, err
			}
			rawJump = d
		case "env":
			d, err := coerceSSHDict("ssh.config", "env", kv[1])
			if err != nil {
				return nil, err
			}
			defaultEnv = d
		case "user", "key", "password", "key_passphrase", "passphrase", "use_agent", "ask_passphrase", "prompt", "ask_password":
			return nil, fmt.Errorf("ssh.config: flat credential parameter %q is not supported; configure target credentials in auth={...}", key)
		case "jump_host", "jump_user", "jump_key", "jump_password", "jump_key_passphrase", "jump_port":
			return nil, fmt.Errorf("ssh.config: flat jump parameter %q is not supported; configure bastion routing in jump={...}", key)
		default:
			filteredKwargs = append(filteredKwargs, kv)
		}
	}

	// Use startype for remaining simple parameters
	var p struct {
		Port              int    `name:"port"`
		Timeout           string `name:"timeout"`
		MaxRetries        int    `name:"max_retries"`
		ExecPolicy        string `name:"exec_policy"`
		ExecMaxWorkers    int    `name:"exec_max_workers"`
		MaxWorkers        int    `name:"max_workers"`
		ExecOnError       string `name:"exec_on_error"`
		KnownHostsFile    string `name:"known_hosts_file"`
		HostKeyCheck      bool   `name:"host_key_check"`
		KeepAliveInterval string `name:"keep_alive_interval"`
		KeepAliveMax      int    `name:"keep_alive_max"`
		Sudo              bool   `name:"sudo"`
		AsUser            string `name:"as_user"`
		Cwd               string `name:"cwd"`
		DryRun            bool   `name:"dry_run"`
	}
	p.HostKeyCheck = true
	if err := startype.Args(args, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}

	// Apply fleet if provided
	if rawFleet != nil && rawFleet != starlark.None {
		if fl, ok := rawFleet.(*fleet.Fleet); ok {
			client.fleet = fl
			for _, r := range fl.Resources() {
				if r.Address != "" {
					client.hosts = append(client.hosts, r.Address)
				}
			}
		} else {
			fl, err := fleet.FromSource(thread, rawFleet)
			if err != nil {
				return nil, fmt.Errorf("ssh.config: invalid fleet argument: %w", err)
			}
			client.fleet = fl
			for _, r := range fl.Resources() {
				if r.Address != "" {
					client.hosts = append(client.hosts, r.Address)
				}
			}
		}
	}

	// Apply hosts shortcut if provided
	if rawHosts != nil && rawHosts != starlark.None {
		hosts, err := parseSSHHosts("ssh.config", rawHosts, false)
		if err != nil {
			return nil, err
		}
		client.hosts = append(client.hosts, hosts...)
	}

	// Synthesize fleet from hosts if only hosts shortcut was provided
	if client.fleet == nil && len(client.hosts) > 0 {
		var resources []fleet.Resource
		for _, h := range client.hosts {
			resources = append(resources, fleet.Resource{
				ID:      h,
				Name:    h,
				Kind:    "host",
				Address: h,
				Labels:  make(map[string]string),
				Data:    make(map[string]any),
			})
		}
		client.fleet = fleet.New(resources)
	}

	// Apply structured auth
	authCfg, err := parseAuthDict(rawAuth)
	if err != nil {
		return nil, fmt.Errorf("ssh.config: %w", err)
	}
	client.user = authCfg.User
	client.keyFile = authCfg.Key
	client.keyPassphrase = authCfg.Passphrase
	client.password = authCfg.Password
	client.useAgent = authCfg.UseAgent
	client.prompt = authCfg.Prompt

	// Apply structured jump
	if rawJump != nil {
		jumpCfg, err := parseJumpDict(rawJump, authCfg)
		if err != nil {
			return nil, fmt.Errorf("ssh.config: %w", err)
		}
		client.jumpHost = jumpCfg.Host
		client.jumpPort = jumpCfg.Port
		client.jumpUser = jumpCfg.User
		client.jumpKeyFile = jumpCfg.Key
		client.jumpKeyPassphrase = jumpCfg.Passphrase
		client.jumpPassword = jumpCfg.Password
		client.jumpUseAgent = jumpCfg.UseAgent
		client.jumpPrompt = jumpCfg.Prompt
		client.jumpHostKeyCheck = jumpCfg.HostKeyCheck
		client.jumpKnownHostsFile = jumpCfg.KnownHostsFile
	}

	if len(client.hosts) == 0 && client.jumpHost == "" {
		if err := libkite.Check(thread, "ssh", "connect", "config", ""); err != nil {
			return nil, err
		}
	} else {
		for _, h := range client.hosts {
			if err := libkite.Check(thread, "ssh", "connect", "config", h); err != nil {
				return nil, err
			}
		}
		if client.jumpHost != "" {
			if err := libkite.Check(thread, "ssh", "connect", "config", client.jumpHost); err != nil {
				return nil, err
			}
		}
	}

	if p.Port > 0 {
		client.port = p.Port
	}
	if p.Timeout != "" {
		d, err := libkite.ParseDuration(p.Timeout, "ssh.config", "timeout")
		if err != nil {
			return nil, err
		}
		client.timeout = d
	}
	if p.MaxRetries > 0 {
		client.maxRetries = p.MaxRetries
	}
	if p.ExecPolicy != "" {
		client.execPolicy = p.ExecPolicy
	}
	if p.ExecMaxWorkers > 0 {
		client.execMaxWorkers = p.ExecMaxWorkers
	} else if p.MaxWorkers > 0 {
		client.execMaxWorkers = p.MaxWorkers
	}
	if p.ExecOnError != "" {
		if p.ExecOnError != "stop" && p.ExecOnError != "continue" {
			return nil, fmt.Errorf("ssh.config: invalid exec_on_error %q (must be \"stop\" or \"continue\")", p.ExecOnError)
		}
		client.execOnError = p.ExecOnError
	} else {
		client.execOnError = "stop"
	}
	if p.KnownHostsFile != "" {
		client.knownHostsFile = p.KnownHostsFile
	}
	client.hostKeyCheck = p.HostKeyCheck
	if p.KeepAliveInterval != "" {
		d, err := libkite.ParseDuration(p.KeepAliveInterval, "ssh.config", "keep_alive_interval")
		if err != nil {
			return nil, err
		}
		client.keepAliveInterval = d
	}
	if p.KeepAliveMax > 0 {
		client.keepAliveMax = p.KeepAliveMax
	}
	if p.AsUser != "" && !isSafeUsername(p.AsUser) {
		return nil, fmt.Errorf("ssh.config: invalid as_user username %q", p.AsUser)
	}
	client.defaultSudo = p.Sudo
	client.defaultAsUser = p.AsUser
	client.defaultCwd = p.Cwd
	if defaultEnv != nil {
		envMap, err := parseSSHEnvDict("ssh.config", defaultEnv, true)
		if err != nil {
			return nil, err
		}
		client.defaultEnv = envMap
	}
	client.dryRun = p.DryRun || (m.config != nil && m.config.DryRun)

	return client, nil
}
