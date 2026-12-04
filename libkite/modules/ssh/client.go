package ssh

import (
	"fmt"
	"sync"
	"time"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/project-starkite/starkite/libkite"
	"github.com/project-starkite/starkite/libkite/fleet"
)

// SSHClient represents a configured SSH client for remote execution.
type SSHClient struct {
	mu                 sync.RWMutex
	thread             *starlark.Thread
	dryRun             bool
	debug              bool
	fleet              *fleet.Fleet
	hosts              []string
	user               string
	keyFile            string
	keyPassphrase      string
	password           string
	useAgent           bool
	prompt             bool
	jumpHost           string
	jumpPort           int
	jumpUser           string
	jumpKeyFile        string
	jumpKeyPassphrase  string
	jumpPassword       string
	jumpUseAgent       bool
	jumpPrompt         bool
	jumpHostKeyCheck   bool
	jumpKnownHostsFile string
	port               int
	timeout            time.Duration
	maxRetries         int
	execPolicy         string // "concurrent" or "linear"
	execMaxWorkers     int
	execOnError        string // "stop" or "continue"
	knownHostsFile     string
	hostKeyCheck       bool
	keepAliveInterval  time.Duration
	keepAliveMax       int
	defaultSudo        bool
	defaultAsUser      string
	defaultEnv         map[string]string
	defaultCwd         string
}

var (
	sshClientProps = []string{
		"auth",
		"exec_max_workers",
		"exec_on_error",
		"exec_policy",
		"fleet",
		"hosts",
		"jump",
	}
	sshClientMethods = []string{
		"add_known_host",
		"check_authorized_key",
		"copy_id",
		"download",
		"exec",
		"find_known_hosts",
		"key_check",
		"keyscan",
		"remove_known_host",
		"scan_host_keys",
		"upload",
	}
	sshClientAttrNames = libkite.AttrNamesWithTry(sshClientProps, sshClientMethods)
)

func (c *SSHClient) String() string        { return fmt.Sprintf("<ssh.client hosts=%v>", c.hosts) }
func (c *SSHClient) Type() string          { return "ssh.client" }
func (c *SSHClient) Freeze()               {}
func (c *SSHClient) Truth() starlark.Bool  { return starlark.Bool(len(c.hosts) > 0) }
func (c *SSHClient) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: ssh.client") }

func (c *SSHClient) method(name string) *starlark.Builtin {
	switch name {
	case "copy_id":
		return starlark.NewBuiltin("ssh.client.copy_id", c.copyId)
	case "scan_host_keys", "keyscan":
		return starlark.NewBuiltin("ssh.client.scan_host_keys", c.scanHostKeys)
	case "check_authorized_key", "key_check":
		return starlark.NewBuiltin("ssh.client.check_authorized_key", c.checkAuthorizedKey)
	case "find_known_hosts":
		return starlark.NewBuiltin("ssh.client.find_known_hosts", c.findKnownHosts)
	case "remove_known_host":
		return starlark.NewBuiltin("ssh.client.remove_known_host", c.removeKnownHost)
	case "add_known_host":
		return starlark.NewBuiltin("ssh.client.add_known_host", c.addKnownHost)
	case "exec":
		return starlark.NewBuiltin("ssh.client.exec", c.exec)
	case "upload":
		return starlark.NewBuiltin("ssh.client.upload", c.upload)
	case "download":
		return starlark.NewBuiltin("ssh.client.download", c.download)
	default:
		return nil
	}
}

func (c *SSHClient) Attr(name string) (starlark.Value, error) {
	if v, ok, err := libkite.TryAttr("ssh.client", name, c.method); ok {
		return v, err
	}
	if b := c.method(name); b != nil {
		return b, nil
	}
	switch name {
	case "hosts":
		elems := make([]starlark.Value, len(c.hosts))
		for i, h := range c.hosts {
			elems[i] = starlark.String(h)
		}
		return starlark.NewList(elems), nil
	case "fleet":
		if c.fleet != nil {
			return c.fleet, nil
		}
		return starlark.None, nil
	case "auth":
		c.mu.RLock()
		keyPassphrase := c.keyPassphrase
		c.mu.RUnlock()
		return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
			"user":       starlark.String(c.user),
			"key":        starlark.String(c.keyFile),
			"passphrase": starlark.String(keyPassphrase),
			"password":   starlark.String(c.password),
			"use_agent":  starlark.Bool(c.useAgent),
			"prompt":     starlark.Bool(c.prompt),
		}), nil
	case "jump":
		if c.jumpHost == "" {
			return starlark.None, nil
		}
		c.mu.RLock()
		jumpKeyPassphrase := c.jumpKeyPassphrase
		c.mu.RUnlock()
		return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
			"host":             starlark.String(c.jumpHost),
			"port":             starlark.MakeInt(c.jumpPort),
			"user":             starlark.String(c.jumpUser),
			"key":              starlark.String(c.jumpKeyFile),
			"passphrase":       starlark.String(jumpKeyPassphrase),
			"password":         starlark.String(c.jumpPassword),
			"use_agent":        starlark.Bool(c.jumpUseAgent),
			"prompt":           starlark.Bool(c.jumpPrompt),
			"host_key_check":   starlark.Bool(c.jumpHostKeyCheck),
			"known_hosts_file": starlark.String(c.jumpKnownHostsFile),
		}), nil
	case "exec_max_workers":
		return starlark.MakeInt(c.execMaxWorkers), nil
	case "exec_on_error":
		return starlark.String(c.execOnError), nil
	case "exec_policy":
		return starlark.String(c.execPolicy), nil
	default:
		return nil, nil
	}
}

func (c *SSHClient) AttrNames() []string {
	return sshClientAttrNames
}
