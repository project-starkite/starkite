package osmod

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
	kiteexec "github.com/project-starkite/starkite/libkite/exec"
)

// cmdResult holds the raw output from a command execution.
type cmdResult struct {
	stdout   string
	stderr   string
	exitCode int
	err      error // non-nil for actual failures (timeout, not found); nil for clean exit (even non-zero)
}

// runCmd parses args, checks permissions, and executes a command directly.
// Returns cmdResult for the caller to interpret, or a Go error for arg parsing failures.
func (m *Module) runCmd(thread *starlark.Thread, args starlark.Tuple, kwargs []starlark.Tuple) (*cmdResult, error) {
	if len(args) < 1 {
		return nil, fmt.Errorf("exec: expected at least 1 argument (cmd)")
	}
	cmdStr, ok := starlark.AsString(args[0])
	if !ok {
		return nil, fmt.Errorf("exec: cmd must be a string, got %s", args[0].Type())
	}

	var execArgs []string
	if len(args) > 2 {
		return nil, fmt.Errorf("exec: expected at most 2 positional arguments (cmd, args), got %d", len(args))
	}
	if len(args) > 1 {
		switch seq := args[1].(type) {
		case *starlark.List:
			for i := range seq.Len() {
				val := seq.Index(i)
				s, ok := starlark.AsString(val)
				if !ok {
					return nil, fmt.Errorf("exec: argument at index %d must be a string, got %s", i, val.Type())
				}
				execArgs = append(execArgs, s)
			}
		case starlark.Tuple:
			for i, val := range seq {
				s, ok := starlark.AsString(val)
				if !ok {
					return nil, fmt.Errorf("exec: argument at index %d must be a string, got %s", i, val.Type())
				}
				execArgs = append(execArgs, s)
			}
		default:
			return nil, fmt.Errorf("exec: second argument must be a list or tuple of strings, got %s", seq.Type())
		}
	} else {
		// Single command string: parse using pure-Go lexical tokenizer
		cmd, parsedArgs, err := kiteexec.Parse(cmdStr)
		if err != nil {
			return nil, fmt.Errorf("os.exec: failed to parse command: %w", err)
		}
		if cmd == "" {
			return nil, fmt.Errorf("os.exec: command cannot be empty")
		}
		cmdStr = cmd
		execArgs = parsedArgs
	}

	var envDict starlark.Value = starlark.None
	var cwdStr starlark.Value = starlark.None
	var timeoutStr starlark.Value = starlark.None
	var useridVal starlark.Value = starlark.None
	var groupidVal starlark.Value = starlark.None
	var inputVal starlark.Value = starlark.None
	var outputVal starlark.Value = starlark.None

	for _, kv := range kwargs {
		key := string(kv[0].(starlark.String))
		switch key {
		case "env":
			envDict = kv[1]
		case "cwd":
			cwdStr = kv[1]
		case "timeout":
			timeoutStr = kv[1]
		case "userid":
			useridVal = kv[1]
		case "groupid":
			groupidVal = kv[1]
		case "input":
			inputVal = kv[1]
		case "output":
			outputVal = kv[1]
		default:
			return nil, fmt.Errorf("os.exec: unexpected keyword argument %q", key)
		}
	}

	m.mu.RLock()
	workDir := m.workDir
	timeout := m.timeout
	baseEnv := make(map[string]string, len(m.env))
	maps.Copy(baseEnv, m.env)
	m.mu.RUnlock()

	if cwdStr != nil && cwdStr != starlark.None {
		s, ok := starlark.AsString(cwdStr)
		if !ok {
			return nil, fmt.Errorf("os.exec: cwd must be a string, got %s", cwdStr.Type())
		}
		if s != "" {
			workDir = s
		}
	}

	if s, ok := starlark.AsString(timeoutStr); ok && s != "" {
		d, err := libkite.ParseDuration(s, "os.exec", "timeout")
		if err != nil {
			return nil, err
		}
		timeout = d
	} else if timeoutStr != nil && timeoutStr != starlark.None {
		return nil, fmt.Errorf("os.exec: timeout must be a duration string (e.g. \"60s\"), got %s", timeoutStr.Type())
	}

	if d, ok, err := libkite.ValueToDict(envDict); err != nil {
		return nil, fmt.Errorf("os.exec: env: %w", err)
	} else if ok {
		for _, item := range d.Items() {
			k, kOk := starlark.AsString(item[0])
			v, vOk := starlark.AsString(item[1])
			if !kOk || !vOk {
				return nil, fmt.Errorf("os.exec: env keys and values must be strings")
			}
			baseEnv[k] = v
		}
	} else if envDict != nil && envDict != starlark.None {
		return nil, fmt.Errorf("os.exec: env must be a dict or struct, got %s", envDict.Type())
	}

	p := execParams{
		cmdStr:     cmdStr,
		execArgs:   execArgs,
		workDir:    workDir,
		envMap:     baseEnv,
		timeout:    timeout,
		useridVal:  useridVal,
		groupidVal: groupidVal,
		inputVal:   inputVal,
		outputVal:  outputVal,
	}

	return m.executeParams(thread, "os.exec", p)
}

// execParams holds parsed parameters for process execution.
type execParams struct {
	cmdStr     string
	execArgs   []string
	workDir    string
	envMap     map[string]string
	timeout    time.Duration
	useridVal  starlark.Value
	groupidVal starlark.Value
	inputVal   starlark.Value
	outputVal  starlark.Value
}

// executeParams handles credential switching, permission checks, and process execution.
func (m *Module) executeParams(thread *starlark.Thread, callerPrefix string, p execParams) (*cmdResult, error) {
	if callerPrefix == "" {
		callerPrefix = "os.exec"
	}

	var targetUID uint32
	var targetGID uint32
	var hasUID bool
	var hasGID bool

	if (p.useridVal != nil && p.useridVal != starlark.None) || (p.groupidVal != nil && p.groupidVal != starlark.None) {
		if !supportsUserSwitch {
			return nil, fmt.Errorf("%s: userid and groupid execution switching is not supported on this platform", callerPrefix)
		}
	}

	if p.useridVal != nil && p.useridVal != starlark.None {
		hasUID = true
		if s, ok := starlark.AsString(p.useridVal); ok {
			u, err := user.Lookup(s)
			if err != nil {
				return nil, fmt.Errorf("%s: failed to resolve username %q: %w", callerPrefix, s, err)
			}
			var uid int
			if _, err := fmt.Sscanf(u.Uid, "%d", &uid); err != nil {
				return nil, fmt.Errorf("%s: invalid system UID %q for user %q: %w", callerPrefix, u.Uid, s, err)
			}
			targetUID = uint32(uid)
		} else if i, ok := p.useridVal.(starlark.Int); ok {
			uid, ok := i.Int64()
			if !ok || uid < 0 {
				return nil, fmt.Errorf("%s: userid cannot be negative or out of range", callerPrefix)
			}
			targetUID = uint32(uid)
		} else {
			return nil, fmt.Errorf("%s: userid must be a string or integer, got %s", callerPrefix, p.useridVal.Type())
		}
	}

	if p.groupidVal != nil && p.groupidVal != starlark.None {
		hasGID = true
		if s, ok := starlark.AsString(p.groupidVal); ok {
			g, err := user.LookupGroup(s)
			if err != nil {
				return nil, fmt.Errorf("%s: failed to resolve groupname %q: %w", callerPrefix, s, err)
			}
			var gid int
			if _, err := fmt.Sscanf(g.Gid, "%d", &gid); err != nil {
				return nil, fmt.Errorf("%s: invalid system GID %q for group %q: %w", callerPrefix, g.Gid, s, err)
			}
			targetGID = uint32(gid)
		} else if i, ok := p.groupidVal.(starlark.Int); ok {
			gid, ok := i.Int64()
			if !ok || gid < 0 {
				return nil, fmt.Errorf("%s: groupid cannot be negative or out of range", callerPrefix)
			}
			targetGID = uint32(gid)
		} else {
			return nil, fmt.Errorf("%s: groupid must be a string or integer, got %s", callerPrefix, p.groupidVal.Type())
		}
	}

	execTarget := resolveExecTarget(p.cmdStr, p.workDir, p.envMap)
	if err := libkite.Check(thread, "os", "exec", "exec", execTarget); err != nil {
		return nil, err
	}
	if hasUID || hasGID {
		if err := libkite.Check(thread, "os", "exec", "switch_identity", execTarget); err != nil {
			return nil, err
		}
	}

	var inputReader io.Reader
	if p.inputVal != nil && p.inputVal != starlark.None {
		switch v := p.inputVal.(type) {
		case starlark.String:
			inputReader = strings.NewReader(string(v))
		case starlark.Bytes:
			inputReader = bytes.NewReader([]byte(v))
		default:
			if sr, ok := p.inputVal.(libkite.StarlarkReader); ok {
				inputReader = sr.Reader()
			} else {
				return nil, fmt.Errorf("%s: input must be a string, bytes, or io.reader, got %s", callerPrefix, p.inputVal.Type())
			}
		}
	}

	var stdoutWriter io.Writer
	if p.outputVal != nil && p.outputVal != starlark.None {
		if sw, ok := p.outputVal.(libkite.StarlarkWriter); ok {
			stdoutWriter = sw.Writer()
		} else {
			return nil, fmt.Errorf("%s: output must be an io.writer, got %s", callerPrefix, p.outputVal.Type())
		}
	}

	defer func() {
		if inputReader != nil {
			if rc, ok := inputReader.(io.Closer); ok {
				rc.Close()
			} else if closer, ok := p.inputVal.(io.Closer); ok {
				closer.Close()
			}
		}
		if stdoutWriter != nil {
			if wc, ok := stdoutWriter.(io.Closer); ok {
				wc.Close()
			} else if closer, ok := p.outputVal.(io.Closer); ok {
				closer.Close()
			}
		}
	}()

	m.mu.RLock()
	isolated := m.isolatedEnv
	m.mu.RUnlock()

	cmdPath := p.cmdStr
	if isolated && !strings.ContainsAny(p.cmdStr, `/\`) && !filepath.IsAbs(p.cmdStr) {
		pathEnv, _ := getPathEnv(p.envMap)
		if pathEnv == "" {
			return &cmdResult{err: fmt.Errorf("%s: executable %q not found in isolated PATH", callerPrefix, p.cmdStr)}, nil
		}
		resolved, lookErr := lookPathIn(p.cmdStr, pathEnv)
		if lookErr != nil {
			return &cmdResult{err: fmt.Errorf("%s: executable %q not found in isolated PATH: %w", callerPrefix, p.cmdStr, lookErr)}, nil
		}
		cmdPath = resolved
	}

	cmd := exec.Command(cmdPath, p.execArgs...)

	configureCredential(cmd, targetUID, targetGID, hasUID, hasGID)
	if p.workDir != "" {
		cmd.Dir = p.workDir
	}

	if isolated {
		cmd.Env = buildEnvSlice(nil, p.envMap)
	} else {
		cmd.Env = buildEnvSlice(os.Environ(), p.envMap)
	}

	if inputReader != nil {
		cmd.Stdin = inputReader
	}

	var stdout, stderr syncBuffer
	if stdoutWriter != nil {
		cmd.Stdout = stdoutWriter
	} else {
		cmd.Stdout = &stdout
	}
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return &cmdResult{err: libkite.WrapOSPermissionError("os", "exec", p.cmdStr, err)}, nil
	}

	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	threadCtx := libkite.ThreadContext(thread)
	timer := time.NewTimer(p.timeout)
	defer timer.Stop()

	var runErr error
	select {
	case runErr = <-done:
	case <-timer.C:
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		select {
		case <-done:
		case <-time.After(100 * time.Millisecond):
		}
		runErr = fmt.Errorf("command timed out after %v", p.timeout)
	case <-threadCtx.Done():
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		select {
		case <-done:
		case <-time.After(100 * time.Millisecond):
		}
		runErr = fmt.Errorf("command canceled: %w", threadCtx.Err())
	}

	res := &cmdResult{
		stdout: stdout.String(),
		stderr: stderr.String(),
	}
	if runErr != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](runErr); ok {
			res.exitCode = exitErr.ExitCode()
		} else {
			res.err = runErr
		}
	}
	return res, nil
}

// syncBuffer is a goroutine-safe bytes.Buffer wrapper so stdout/stderr reads on
// timeout or cancellation never race with background pipe draining.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// resolveExecTarget returns the filesystem path that a command's permission
// check should be matched against: the resolved location of the binary the
// command runs.
func resolveExecTarget(cmdStr, workDir string, env map[string]string) string {
	bin := strings.TrimSpace(cmdStr)
	if bin == "" {
		return cmdStr
	}
	if fields := strings.Fields(bin); len(fields) > 0 && !fileExists(bin) {
		bin = fields[0]
	}

	baseDir := workDir
	if baseDir == "" {
		baseDir, _ = os.Getwd()
	}

	if strings.ContainsAny(bin, `/\`) || filepath.IsAbs(bin) {
		if !filepath.IsAbs(bin) && baseDir != "" {
			bin = filepath.Join(baseDir, bin)
		}
		return libkite.CanonicalizeExecPath(bin)
	}

	if pathEnv, ok := getPathEnv(env); ok && pathEnv != "" {
		if resolved, err := lookPathIn(bin, pathEnv); err == nil {
			return libkite.CanonicalizeExecPath(resolved)
		}
	}
	if resolved, err := exec.LookPath(bin); err == nil {
		return libkite.CanonicalizeExecPath(resolved)
	}
	return bin
}

func fileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

func formatExecResult(res *cmdResult) (starlark.Value, error) {
	if res.err != nil {
		return nil, res.err
	}
	if res.exitCode != 0 {
		errMsg := strings.TrimSpace(res.stderr)
		if errMsg == "" {
			errMsg = strings.TrimSpace(res.stdout)
		}
		return nil, fmt.Errorf("command failed (exit code %d): %s", res.exitCode, errMsg)
	}
	if res.stderr != "" {
		return starlark.String(res.stderr + " " + res.stdout), nil
	}
	return starlark.String(res.stdout), nil
}

func formatTryExecResult(res *cmdResult) *ExecResult {
	if res.err != nil {
		return &ExecResult{exitCode: -1, errMsg: res.err.Error()}
	}
	return &ExecResult{
		stdout:   res.stdout,
		stderr:   res.stderr,
		exitCode: res.exitCode,
	}
}

// execCmd runs a command and returns the output as a string.
// On non-zero exit, returns a Starlark error. On success with non-empty stderr,
// returns stderr + stdout combined so warnings are not silently lost.
func (m *Module) execCmd(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if m.config != nil && m.config.DryRun {
		if len(args) < 1 {
			return nil, fmt.Errorf("exec: expected at least 1 argument (cmd)")
		}
		cmdStr, _ := starlark.AsString(args[0])
		return starlark.String(fmt.Sprintf("[DRY RUN] Would execute: %s", cmdStr)), nil
	}

	res, err := m.runCmd(thread, args, kwargs)
	if err != nil {
		return nil, err
	}
	return formatExecResult(res)
}

// tryExecCmd runs a command and returns an ExecResult directly.
// Never raises a Starlark error — all outcomes are captured in the ExecResult.
func (m *Module) tryExecCmd(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if m.config != nil && m.config.DryRun {
		if len(args) < 1 {
			return nil, fmt.Errorf("exec: expected at least 1 argument (cmd)")
		}
		cmdStr, _ := starlark.AsString(args[0])
		return &ExecResult{
			stdout: fmt.Sprintf("[DRY RUN] Would execute: %s", cmdStr),
		}, nil
	}

	res, err := m.runCmd(thread, args, kwargs)
	if err != nil {
		return nil, err
	}
	return formatTryExecResult(res), nil
}

// ExecResult is a Starlark value returned by try_exec with flattened access
// to stdout, stderr, code, ok, and error — no nested .value required.
// Truth() returns ok, so `if result:` works as a success check.
type ExecResult struct {
	stdout   string
	stderr   string
	exitCode int
	errMsg   string // non-empty for actual failures (timeout, not found)
}

var (
	_ starlark.Value    = (*ExecResult)(nil)
	_ starlark.HasAttrs = (*ExecResult)(nil)
)

func (r *ExecResult) isOK() bool { return r.exitCode == 0 && r.errMsg == "" }

func (r *ExecResult) String() string {
	if r.isOK() {
		return fmt.Sprintf("ExecResult(ok=True, code=%d)", r.exitCode)
	}
	return fmt.Sprintf("ExecResult(ok=False, code=%d, error=%q)", r.exitCode, r.errorString())
}

func (r *ExecResult) Type() string         { return "ExecResult" }
func (r *ExecResult) Freeze()              {}
func (r *ExecResult) Truth() starlark.Bool { return starlark.Bool(r.isOK()) }
func (r *ExecResult) Hash() (uint32, error) {
	return 0, fmt.Errorf("unhashable type: ExecResult")
}

func (r *ExecResult) errorString() string {
	if r.errMsg != "" {
		return r.errMsg
	}
	if r.exitCode != 0 {
		return strings.TrimSpace(r.stderr)
	}
	return ""
}

func (r *ExecResult) Attr(name string) (starlark.Value, error) {
	switch name {
	case "ok":
		return starlark.Bool(r.isOK()), nil
	case "stdout":
		return starlark.String(r.stdout), nil
	case "stderr":
		return starlark.String(r.stderr), nil
	case "code":
		return starlark.MakeInt(r.exitCode), nil
	case "error", "err":
		return starlark.String(r.errorString()), nil
	}
	return nil, nil
}

func (r *ExecResult) AttrNames() []string {
	return []string{"code", "err", "error", "ok", "stderr", "stdout"}
}

// which finds an executable in PATH.
func (m *Module) which(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Name string `name:"name" position:"0" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "os", "exec", "which", p.Name); err != nil {
		return nil, err
	}

	m.mu.RLock()
	isolated := m.isolatedEnv
	pathEnv, hasPath := getPathEnv(m.env)
	m.mu.RUnlock()

	if isolated {
		if !hasPath {
			return starlark.None, nil
		}
		path, err := lookPathIn(p.Name, pathEnv)
		if err != nil {
			return starlark.None, nil
		}
		return starlark.String(path), nil
	}

	path, err := exec.LookPath(p.Name)
	if err != nil {
		return starlark.None, nil
	}
	return starlark.String(path), nil
}

func lookPathIn(file string, pathList string) (string, error) {
	if strings.Contains(file, "/") || (runtime.GOOS == "windows" && strings.Contains(file, "\\")) {
		if fi, err := os.Stat(file); err == nil && !fi.IsDir() {
			if runtime.GOOS == "windows" || fi.Mode()&0111 != 0 {
				return file, nil
			}
		}
		return "", exec.ErrNotFound
	}
	exts := []string{""}
	if runtime.GOOS == "windows" {
		if filepath.Ext(file) == "" {
			pathext := os.Getenv("PATHEXT")
			if pathext == "" {
				pathext = ".COM;.EXE;.BAT;.CMD"
			}
			exts = filepath.SplitList(pathext)
		}
	}

	for _, dir := range filepath.SplitList(pathList) {
		if dir == "" {
			dir = "."
		}
		for _, ext := range exts {
			target := filepath.Join(dir, file+ext)
			if fi, err := os.Stat(target); err == nil && !fi.IsDir() {
				if runtime.GOOS == "windows" || fi.Mode()&0111 != 0 {
					return target, nil
				}
			}
		}
	}
	return "", exec.ErrNotFound
}
