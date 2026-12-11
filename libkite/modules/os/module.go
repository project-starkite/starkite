// Package osmod provides OS operations for starkite.
// Named osmod to avoid conflict with Go's os package.
package osmod

import (
	"fmt"
	"io"
	"maps"
	"os"
	"os/user"
	"sync"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/project-starkite/starkite/libkite"
)

const ModuleName libkite.ModuleName = "os"

// Module implements OS operations.
type Module struct {
	once    sync.Once
	module  starlark.Value
	aliases starlark.StringDict
	config  *libkite.ModuleConfig

	// Provider configuration for exec
	env         map[string]string
	isolatedEnv bool
	scrubWarned map[string]bool
	diagWriter  io.Writer
	workDir     string
	timeout     time.Duration
	mu          sync.RWMutex
}

func New() *Module {
	return &Module{
		env:         make(map[string]string),
		scrubWarned: make(map[string]bool),
		diagWriter:  os.Stderr,
		timeout:     60 * time.Second,
	}
}

// SetDiagWriter overrides the writer used for diagnostic warnings (defaults to os.Stderr).
func (m *Module) SetDiagWriter(w io.Writer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.diagWriter = w
}

// NewWithConfig creates an os module initialized with the given ModuleConfig.
func NewWithConfig(config *libkite.ModuleConfig) *Module {
	m := New()
	m.config = config
	if config != nil && config.Env != nil {
		m.isolatedEnv = true
		m.env = maps.Clone(config.Env)
	}
	return m
}

func (m *Module) Name() libkite.ModuleName { return ModuleName }

func (m *Module) Description() string {
	return "os provides operating system operations: env, cwd, exec, which, user info"
}

func (m *Module) Load(config *libkite.ModuleConfig) (starlark.StringDict, error) {
	m.once.Do(func() {
		m.config = config
		if config != nil && config.Env != nil {
			m.mu.Lock()
			m.isolatedEnv = true
			m.env = maps.Clone(config.Env)
			m.mu.Unlock()
		}

		members := starlark.StringDict{
			// Environment
			"env":    starlark.NewBuiltin("os.env", m.env_),
			"setenv": starlark.NewBuiltin("os.setenv", m.setenv),

			// Working directory
			"cwd":      starlark.NewBuiltin("os.cwd", m.cwd),
			"chdir":    starlark.NewBuiltin("os.chdir", m.chdir),
			"temp_dir": starlark.NewBuiltin("os.temp_dir", m.tempDir),

			// System
			"hostname": starlark.NewBuiltin("os.hostname", m.hostname),

			// Process
			"pid":  starlark.NewBuiltin("os.pid", m.pid),
			"ppid": starlark.NewBuiltin("os.ppid", m.ppid),
			"exit": starlark.NewBuiltin("os.exit", m.exit),

			// Command execution
			"exec":       starlark.NewBuiltin("os.exec", m.execCmd),
			"try_exec":   starlark.NewBuiltin("os.try_exec", m.tryExecCmd),
			"which":      starlark.NewBuiltin("os.which", m.which),
			"shell":      starlark.NewBuiltin("os.shell", m.shell),
			"sh":         starlark.NewBuiltin("os.sh", m.sh),
			"bash":       starlark.NewBuiltin("os.bash", m.bash),
			"zsh":        starlark.NewBuiltin("os.zsh", m.zsh),
			"cmdexe":     starlark.NewBuiltin("os.cmdexe", m.cmdexe),
			"powershell": starlark.NewBuiltin("os.powershell", m.powershell),

			// User info
			"username": starlark.NewBuiltin("os.username", m.username),
			"userid":   starlark.NewBuiltin("os.userid", m.userid),
			"groupid":  starlark.NewBuiltin("os.groupid", m.groupid),
			"home":     starlark.NewBuiltin("os.home", m.home),
		}

		m.module = libkite.NewTryModule(string(ModuleName), members)

		// Create global aliases
		m.aliases = starlark.StringDict{
			"env":        starlark.NewBuiltin("env", m.env_),
			"setenv":     starlark.NewBuiltin("setenv", m.setenv),
			"cwd":        starlark.NewBuiltin("cwd", m.cwd),
			"chdir":      starlark.NewBuiltin("chdir", m.chdir),
			"temp_dir":   starlark.NewBuiltin("temp_dir", m.tempDir),
			"hostname":   starlark.NewBuiltin("hostname", m.hostname),
			"pid":        starlark.NewBuiltin("pid", m.pid),
			"ppid":       starlark.NewBuiltin("ppid", m.ppid),
			"exit":       starlark.NewBuiltin("exit", m.exit),
			"exec":       starlark.NewBuiltin("exec", m.execCmd),
			"try_exec":   starlark.NewBuiltin("try_exec", m.tryExecCmd),
			"which":      starlark.NewBuiltin("which", m.which),
			"shell":      starlark.NewBuiltin("shell", m.shell),
			"sh":         starlark.NewBuiltin("sh", m.sh),
			"bash":       starlark.NewBuiltin("bash", m.bash),
			"zsh":        starlark.NewBuiltin("zsh", m.zsh),
			"cmdexe":     starlark.NewBuiltin("cmdexe", m.cmdexe),
			"powershell": starlark.NewBuiltin("powershell", m.powershell),
			"username":   starlark.NewBuiltin("username", m.username),
			"userid":     starlark.NewBuiltin("userid", m.userid),
			"groupid":    starlark.NewBuiltin("groupid", m.groupid),
			"home":       starlark.NewBuiltin("home", m.home),
			// User alias struct
			"user": m.createUserAlias(),
		}
	})

	return starlark.StringDict{string(ModuleName): m.module}, nil
}

func (m *Module) Aliases() starlark.StringDict {
	return m.aliases
}

func (m *Module) FactoryMethod() string { return "" }

// ExportedTypes implements libkite.TypedModule.
func (m *Module) ExportedTypes() []libkite.TypeDescriptor {
	return []libkite.TypeDescriptor{
		{
			Name:  "os.shell",
			Doc:   "Configured shell runner exposing exec and try_exec methods.",
			Value: &Shell{},
			Returns: map[string]string{
				"try_exec": "os.exec_result",
			},
		},
		{
			Name:  "os.exec_result",
			Doc:   "Non-raising command outcome from os.try_exec or shell.try_exec.",
			Value: &ExecResult{},
		},
	}
}

// createUserAlias creates a struct with user-related functions.
func (m *Module) createUserAlias() starlark.Value {
	return starlarkstruct.FromStringDict(starlark.String("user"), starlark.StringDict{
		"name": starlark.NewBuiltin("user.name", m.username),
		"id":   starlark.NewBuiltin("user.id", m.userid),
		"gid":  starlark.NewBuiltin("user.gid", m.groupid),
		"home": starlark.NewBuiltin("user.home", m.home),
	})
}

// cwd returns the current working directory.
func (m *Module) cwd(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 || len(kwargs) > 0 {
		return nil, fmt.Errorf("cwd takes no arguments")
	}

	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	return starlark.String(dir), nil
}

// chdir changes the current working directory.
func (m *Module) chdir(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Path string `name:"path" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "os", "process", "chdir", p.Path); err != nil {
		return nil, err
	}

	if err := os.Chdir(p.Path); err != nil {
		return nil, err
	}
	return starlark.None, nil
}

// tempDir returns the operating system's default directory for temporary files.
func (m *Module) tempDir(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 || len(kwargs) > 0 {
		return nil, fmt.Errorf("temp_dir takes no arguments")
	}
	return starlark.String(os.TempDir()), nil
}

// hostname returns the system hostname.
func (m *Module) hostname(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 || len(kwargs) > 0 {
		return nil, fmt.Errorf("hostname takes no arguments")
	}

	host, err := os.Hostname()
	if err != nil {
		return nil, err
	}
	return starlark.String(host), nil
}

// pid returns the current process ID.
func (m *Module) pid(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 || len(kwargs) > 0 {
		return nil, fmt.Errorf("pid takes no arguments")
	}
	return starlark.MakeInt(os.Getpid()), nil
}

// ppid returns the parent process ID.
func (m *Module) ppid(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 || len(kwargs) > 0 {
		return nil, fmt.Errorf("ppid takes no arguments")
	}
	return starlark.MakeInt(os.Getppid()), nil
}

// exit exits the script with an optional exit code.
func (m *Module) exit(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Code int `name:"code" position:"0"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "os", "process", "exit", fmt.Sprintf("%d", p.Code)); err != nil {
		return nil, err
	}

	return nil, libkite.NewExitError(p.Code)
}

// username returns the current user's username.
func (m *Module) username(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 || len(kwargs) > 0 {
		return nil, fmt.Errorf("username takes no arguments")
	}

	u, err := user.Current()
	if err != nil {
		return nil, err
	}
	return starlark.String(u.Username), nil
}

// userid returns the current user's UID.
func (m *Module) userid(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 || len(kwargs) > 0 {
		return nil, fmt.Errorf("userid takes no arguments")
	}

	u, err := user.Current()
	if err != nil {
		return nil, err
	}
	return starlark.String(u.Uid), nil
}

// groupid returns the current user's primary GID.
func (m *Module) groupid(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 || len(kwargs) > 0 {
		return nil, fmt.Errorf("groupid takes no arguments")
	}

	u, err := user.Current()
	if err != nil {
		return nil, err
	}
	return starlark.String(u.Gid), nil
}

// home returns the current user's home directory.
func (m *Module) home(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 || len(kwargs) > 0 {
		return nil, fmt.Errorf("home takes no arguments")
	}

	u, err := user.Current()
	if err != nil {
		return nil, err
	}
	return starlark.String(u.HomeDir), nil
}
