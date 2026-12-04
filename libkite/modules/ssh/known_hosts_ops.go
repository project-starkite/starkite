package ssh

import (
	"fmt"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
)

// sshFindKnownHosts implements `ssh.find_known_hosts(host, path=None, port=22)`.
func (m *Module) sshFindKnownHosts(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Host string `name:"host" position:"0"`
		Path string `name:"path"`
		Port int    `name:"port"`
	}
	p.Port = 22
	p.Path = "~/.ssh/known_hosts"

	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "ssh", "connect", "find_known_hosts", p.Host); err != nil {
		return nil, err
	}
	expandedFind, err := expandPath(p.Path)
	if err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "read", "find_known_hosts", libkite.CanonicalizePath(expandedFind)); err != nil {
		return nil, err
	}

	entries, err := findKnownHosts(p.Path, p.Host, p.Port)
	if err != nil {
		return nil, err
	}

	elems := make([]starlark.Value, len(entries))
	for i, e := range entries {
		elems[i] = newSSHKnownHostEntry(e)
	}
	return starlark.NewList(elems), nil
}

// sshRemoveKnownHost implements `ssh.remove_known_host(host, path=None, port=22)`.
func (m *Module) sshRemoveKnownHost(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Host string `name:"host" position:"0"`
		Path string `name:"path"`
		Port int    `name:"port"`
	}
	p.Port = 22
	p.Path = "~/.ssh/known_hosts"

	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "ssh", "connect", "remove_known_host", p.Host); err != nil {
		return nil, err
	}
	expandedRem, err := expandPath(p.Path)
	if err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "remove_known_host", libkite.CanonicalizePath(expandedRem)); err != nil {
		return nil, err
	}

	dryRun := m.config != nil && m.config.DryRun
	count, err := removeKnownHost(p.Path, p.Host, p.Port, dryRun)
	if err != nil {
		return nil, err
	}

	return starlark.MakeInt(count), nil
}

// sshAddKnownHost implements `ssh.add_known_host(host, key, path=None, hash=True, port=22, comment="")`.
func (m *Module) sshAddKnownHost(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Host    string `name:"host" position:"0"`
		Key     string `name:"key" position:"1"`
		Path    string `name:"path"`
		Hash    bool   `name:"hash"`
		Port    int    `name:"port"`
		Comment string `name:"comment"`
	}
	p.Port = 22
	p.Path = "~/.ssh/known_hosts"
	p.Hash = true

	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "ssh", "connect", "add_known_host", p.Host); err != nil {
		return nil, err
	}
	expandedAdd, err := expandPath(p.Path)
	if err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "add_known_host", libkite.CanonicalizePath(expandedAdd)); err != nil {
		return nil, err
	}

	dryRun := m.config != nil && m.config.DryRun
	entry, err := addKnownHost(p.Path, p.Host, p.Key, p.Hash, p.Port, p.Comment, dryRun)
	if err != nil {
		return nil, err
	}

	return newSSHKnownHostEntry(entry), nil
}

// findKnownHosts implements `client.find_known_hosts(host=None, path=None, port=None)`.
func (c *SSHClient) findKnownHosts(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Host string `name:"host"`
		Path string `name:"path"`
		Port int    `name:"port"`
	}
	p.Port = c.port
	p.Path = c.knownHostsFile
	if p.Path == "" {
		p.Path = "~/.ssh/known_hosts"
	}

	if len(args) > 0 {
		s, ok := starlark.AsString(args[0])
		if !ok {
			return nil, fmt.Errorf("ssh.client.find_known_hosts: 'host' must be a string, got %s", args[0].Type())
		}
		p.Host = s
		args = args[1:]
	}

	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	var hosts []string
	if p.Host != "" {
		hosts = []string{p.Host}
	} else {
		hosts = c.hosts
	}

	if len(hosts) == 0 {
		return nil, fmt.Errorf("ssh.client.find_known_hosts: no target hosts configured")
	}

	expandedFind, err := expandPath(p.Path)
	if err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "read", "find_known_hosts", libkite.CanonicalizePath(expandedFind)); err != nil {
		return nil, err
	}

	var allEntries []*KnownHostEntry
	for _, h := range hosts {
		if err := libkite.Check(thread, "ssh", "connect", "find_known_hosts", h); err != nil {
			return nil, err
		}
		entries, err := findKnownHosts(p.Path, h, p.Port)
		if err != nil {
			return nil, err
		}
		allEntries = append(allEntries, entries...)
	}

	elems := make([]starlark.Value, len(allEntries))
	for i, e := range allEntries {
		elems[i] = newSSHKnownHostEntry(e)
	}
	return starlark.NewList(elems), nil
}

// removeKnownHost implements `client.remove_known_host(host=None, path=None, port=None)`.
func (c *SSHClient) removeKnownHost(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Host string `name:"host"`
		Path string `name:"path"`
		Port int    `name:"port"`
	}
	p.Port = c.port
	p.Path = c.knownHostsFile
	if p.Path == "" {
		p.Path = "~/.ssh/known_hosts"
	}

	if len(args) > 0 {
		s, ok := starlark.AsString(args[0])
		if !ok {
			return nil, fmt.Errorf("ssh.client.remove_known_host: 'host' must be a string, got %s", args[0].Type())
		}
		p.Host = s
		args = args[1:]
	}

	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	var hosts []string
	if p.Host != "" {
		hosts = []string{p.Host}
	} else {
		hosts = c.hosts
	}

	if len(hosts) == 0 {
		return nil, fmt.Errorf("ssh.client.remove_known_host: no target hosts configured")
	}

	expandedRem, err := expandPath(p.Path)
	if err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "remove_known_host", libkite.CanonicalizePath(expandedRem)); err != nil {
		return nil, err
	}

	total := 0
	for _, h := range hosts {
		if err := libkite.Check(thread, "ssh", "connect", "remove_known_host", h); err != nil {
			return nil, err
		}
		count, err := removeKnownHost(p.Path, h, p.Port, c.dryRun)
		if err != nil {
			return nil, err
		}
		total += count
	}

	return starlark.MakeInt(total), nil
}

// addKnownHost implements `client.add_known_host(key, host=None, path=None, hash=True, port=None, comment="")`.
func (c *SSHClient) addKnownHost(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Key     string `name:"key"`
		Host    string `name:"host"`
		Path    string `name:"path"`
		Hash    bool   `name:"hash"`
		Port    int    `name:"port"`
		Comment string `name:"comment"`
	}
	p.Port = c.port
	p.Hash = true
	p.Path = c.knownHostsFile
	if p.Path == "" {
		p.Path = "~/.ssh/known_hosts"
	}

	if len(args) > 0 {
		s, ok := starlark.AsString(args[0])
		if !ok {
			return nil, fmt.Errorf("ssh.client.add_known_host: 'key' must be a string, got %s", args[0].Type())
		}
		p.Key = s
		args = args[1:]
	}

	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	targetHost := p.Host
	if targetHost == "" && len(c.hosts) > 0 {
		targetHost = c.hosts[0]
	}
	if targetHost == "" {
		return nil, fmt.Errorf("ssh.client.add_known_host: 'host' is required")
	}

	if err := libkite.Check(thread, "ssh", "connect", "add_known_host", targetHost); err != nil {
		return nil, err
	}
	expandedAdd, err := expandPath(p.Path)
	if err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "fs", "write", "add_known_host", libkite.CanonicalizePath(expandedAdd)); err != nil {
		return nil, err
	}

	entry, err := addKnownHost(p.Path, targetHost, p.Key, p.Hash, p.Port, p.Comment, c.dryRun)
	if err != nil {
		return nil, err
	}

	return newSSHKnownHostEntry(entry), nil
}
