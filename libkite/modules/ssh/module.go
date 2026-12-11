// Package ssh provides SSH remote execution for starkite.
// This is a factory module: ssh.config() returns an SSH client.
package ssh

import (
	"fmt"
	"os"
	"os/user"
	"sync"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/project-starkite/starkite/libkite"
)

const ModuleName libkite.ModuleName = "ssh"

// Module implements SSH remote execution.
type Module struct {
	once   sync.Once
	module starlark.Value
	config *libkite.ModuleConfig
}

func New() *Module { return &Module{} }

func (m *Module) Name() libkite.ModuleName { return ModuleName }

func (m *Module) Description() string {
	return "ssh provides SSH remote execution: config() returns a client for remote commands"
}

func (m *Module) Load(config *libkite.ModuleConfig) (starlark.StringDict, error) {
	m.once.Do(func() {
		m.config = config
		members := starlark.StringDict{
			"config":               starlark.NewBuiltin("ssh.config", m.sshConfig),
			"copy_id":              starlark.NewBuiltin("ssh.copy_id", m.sshCopyId),
			"exec":                 starlark.NewBuiltin("ssh.exec", m.sshExec),
			"keygen":               starlark.NewBuiltin("ssh.keygen", m.sshKeygen),
			"scan_host_keys":       starlark.NewBuiltin("ssh.scan_host_keys", m.sshScanHostKeys),
			"check_authorized_key": starlark.NewBuiltin("ssh.check_authorized_key", m.sshCheckAuthorizedKey),
			"find_known_hosts":     starlark.NewBuiltin("ssh.find_known_hosts", m.sshFindKnownHosts),
			"remove_known_host":    starlark.NewBuiltin("ssh.remove_known_host", m.sshRemoveKnownHost),
			"add_known_host":       starlark.NewBuiltin("ssh.add_known_host", m.sshAddKnownHost),
			// Backwards-compatible aliases
			"keyscan":   starlark.NewBuiltin("ssh.keyscan", m.sshScanHostKeys),
			"key_check": starlark.NewBuiltin("ssh.key_check", m.sshCheckAuthorizedKey),
		}
		if config != nil && config.TestMode {
			members["test_server"] = starlark.NewBuiltin("ssh.test_server", m.testserverFactory)
			members["test_key"] = starlark.NewBuiltin("ssh.test_key", m.testKeyFactory)
		}
		m.module = libkite.NewTryModule(string(ModuleName), members)
	})
	return starlark.StringDict{string(ModuleName): m.module}, nil
}

func (m *Module) Aliases() starlark.StringDict { return nil }

func (m *Module) FactoryMethod() string { return "config" }

func defaultUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return "root"
}

func newSSHKeyPair(kp *KeyPair) starlark.Value {
	return starlarkstruct.FromStringDict(starlark.String("SSHKeyPair"), starlark.StringDict{
		"public_key":  starlark.String(kp.PublicKey),
		"private_key": starlark.String(kp.PrivateKey),
		"fingerprint": starlark.String(kp.Fingerprint),
		"type":        starlark.String(kp.Type),
		"comment":     starlark.String(kp.Comment),
		"path":        starlark.String(kp.Path),
		"pub_path":    starlark.String(kp.PubPath),
	})
}

// sshKeygen generates an in-memory or on-disk SSH keypair.
func (m *Module) sshKeygen(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Type       string `name:"type" position:"0"`
		Bits       int    `name:"bits"`
		Comment    string `name:"comment"`
		Passphrase string `name:"passphrase"`
		Path       string `name:"path"`
		Overwrite  bool   `name:"overwrite"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "ssh", "connect", "keygen", p.Path); err != nil {
		return nil, err
	}
	if p.Path != "" {
		expanded, err := expandPath(p.Path)
		if err != nil {
			return nil, fmt.Errorf("ssh.keygen: %w", err)
		}
		if err := libkite.Check(thread, "fs", "write", "keygen", libkite.CanonicalizePath(expanded)); err != nil {
			return nil, err
		}
	}

	kp, err := GenerateKeyPairWithOptions(KeyGenOptions{
		Type:       p.Type,
		Bits:       p.Bits,
		Comment:    p.Comment,
		Passphrase: p.Passphrase,
		Path:       p.Path,
		Overwrite:  p.Overwrite,
	})
	if err != nil {
		return nil, fmt.Errorf("ssh.keygen: %w", err)
	}

	return newSSHKeyPair(kp), nil
}

// sshExec executes a command or pipeline in a single one-shot call across explicit target hosts.
// Usage: ssh.exec("uptime", hosts=["192.168.1.10"], user="root", key="~/.ssh/id_ed25519", use_agent=True)
func (m *Module) sshExec(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var execArgs starlark.Tuple
	var rawCmd starlark.Value
	var rawCommands starlark.Value
	var rawHosts starlark.Value
	var defaultEnv *starlark.Dict

	if len(args) > 0 {
		rawCmd = args[0]
		if len(args) > 1 {
			execArgs = args[1:]
		}
	}

	var p struct {
		User         string `name:"user"`
		Key          string `name:"key"`
		Passphrase   string `name:"passphrase"`
		Password     string `name:"password"`
		UseAgent     bool   `name:"use_agent"`
		Prompt       bool   `name:"prompt"`
		Port         int    `name:"port"`
		Timeout      string `name:"timeout"`
		Sudo         bool   `name:"sudo"`
		AsUser       string `name:"as_user"`
		Cwd          string `name:"cwd"`
		DryRun       bool   `name:"dry_run"`
		HostKeyCheck bool   `name:"host_key_check"`
		ExecOnError  string `name:"exec_on_error"`
	}
	p.HostKeyCheck = true

	var remainingKwargs []starlark.Tuple
	for _, kv := range kwargs {
		key := string(kv[0].(starlark.String))
		switch key {
		case "cmd":
			rawCmd = kv[1]
		case "commands":
			rawCommands = kv[1]
		case "hosts":
			rawHosts = kv[1]
		case "fleet":
			return nil, fmt.Errorf("ssh.exec: 'fleet' parameter is not supported in module-scope functions; use ssh.config(fleet=...) instead")
		case "jump", "jump_host", "jump_user", "jump_key", "jump_password", "jump_key_passphrase", "jump_port":
			return nil, fmt.Errorf("ssh.exec: bastion/jump host routing is not supported in module-scope functions; use ssh.config(jump={...}) instead")
		case "env":
			d, err := coerceSSHDict("ssh.exec", "env", kv[1])
			if err != nil {
				return nil, err
			}
			defaultEnv = d
		default:
			remainingKwargs = append(remainingKwargs, kv)
		}
	}

	if err := startype.Args(nil, remainingKwargs).Go(&p); err != nil {
		return nil, err
	}

	if rawHosts == nil || rawHosts == starlark.None {
		return nil, fmt.Errorf("ssh.exec: missing required parameter 'hosts'")
	}

	hosts, err := parseSSHHosts("ssh.exec", rawHosts, false)
	if err != nil {
		return nil, err
	}
	if len(hosts) == 0 {
		return nil, fmt.Errorf("ssh.exec: 'hosts' cannot be empty")
	}

	user := p.User
	if user == "" {
		user = defaultUser()
	}
	port := p.Port
	if port <= 0 {
		port = 22
	}
	timeout := 30 * time.Second
	if p.Timeout != "" {
		d, err := libkite.ParseDuration(p.Timeout, "ssh.exec", "timeout")
		if err != nil {
			return nil, err
		}
		timeout = d
	}

	client := &SSHClient{
		thread:            thread,
		dryRun:            p.DryRun || (m.config != nil && m.config.DryRun),
		debug:             m.config != nil && m.config.Debug,
		hosts:             hosts,
		user:              user,
		keyFile:           p.Key,
		keyPassphrase:     p.Passphrase,
		password:          p.Password,
		useAgent:          p.UseAgent,
		prompt:            p.Prompt,
		port:              port,
		timeout:           timeout,
		maxRetries:        3,
		execPolicy:        "concurrent",
		execOnError:       p.ExecOnError,
		hostKeyCheck:      p.HostKeyCheck,
		keepAliveInterval: 30 * time.Second,
		keepAliveMax:      3,
		defaultSudo:       p.Sudo,
		defaultAsUser:     p.AsUser,
		defaultCwd:        p.Cwd,
	}
	if defaultEnv != nil {
		envMap, err := parseSSHEnvDict("ssh.exec", defaultEnv, false)
		if err != nil {
			return nil, err
		}
		client.defaultEnv = envMap
	}

	var callArgs starlark.Tuple
	var callKwargs []starlark.Tuple
	if rawCmd != nil {
		callArgs = append(starlark.Tuple{rawCmd}, execArgs...)
	}
	if rawCommands != nil {
		callKwargs = append(callKwargs, starlark.Tuple{starlark.String("commands"), rawCommands})
	}

	return client.exec(thread, fn, callArgs, callKwargs)
}

// ExportedTypes implements libkite.TypedModule.
func (m *Module) ExportedTypes() []libkite.TypeDescriptor {
	return []libkite.TypeDescriptor{
		{
			Name:  "ssh.client",
			Doc:   "SSH client object for remote execution, file transfer, and host management.",
			Value: &SSHClient{},
			Returns: map[string]string{
				"fleet": "fleet.fleet",
			},
		},
	}
}
