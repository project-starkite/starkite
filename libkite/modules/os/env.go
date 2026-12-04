package osmod

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
)

func hostEnvExists(name string) bool {
	if _, ok := os.LookupEnv(name); ok {
		return true
	}
	if namesStr, ok := os.LookupEnv("STARKITE_HOST_ENV_NAMES"); ok {
		for k := range strings.SplitSeq(namesStr, ",") {
			if strings.EqualFold(k, name) {
				return true
			}
		}
	}
	if runtime.GOOS == "windows" {
		for _, entry := range os.Environ() {
			k, _, _ := strings.Cut(entry, "=")
			if strings.EqualFold(k, name) {
				return true
			}
		}
	}
	return false
}

// env_ returns the value of an environment variable.
// Named env_ to avoid conflict with the env field.
func (m *Module) env_(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Name    string `name:"name" position:"0" required:"true"`
		Default string `name:"default" position:"1"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "os", "env", "env", p.Name); err != nil {
		return nil, err
	}

	m.mu.RLock()
	val, ok := m.env[p.Name]
	if !ok && runtime.GOOS == "windows" {
		for k, v := range m.env {
			if strings.EqualFold(k, p.Name) {
				val = v
				ok = true
				break
			}
		}
	}
	isolated := m.isolatedEnv
	m.mu.RUnlock()

	if ok {
		return starlark.String(val), nil
	}
	if isolated {
		debugActive := m.config != nil && m.config.Debug
		if !debugActive {
			if rt := libkite.GetRuntime(thread); rt != nil && rt.Debug() {
				debugActive = true
			}
		}
		if debugActive && hostEnvExists(p.Name) {
			m.mu.Lock()
			if m.scrubWarned == nil {
				m.scrubWarned = make(map[string]bool)
			}
			alreadyWarned := m.scrubWarned[p.Name]
			if !alreadyWarned {
				m.scrubWarned[p.Name] = true
			}
			w := m.diagWriter
			if w == nil {
				w = os.Stderr
			}
			m.mu.Unlock()
			if !alreadyWarned {
				fmt.Fprintln(w, libkite.FormatEnvScrubbedDiagnostic(p.Name))
			}
		}
		return starlark.String(p.Default), nil
	}

	if value, ok := os.LookupEnv(p.Name); ok {
		return starlark.String(value), nil
	}
	return starlark.String(p.Default), nil
}

// setenv sets an environment variable.
func (m *Module) setenv(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Name  string `name:"name" position:"0" required:"true"`
		Value string `name:"value" position:"1" required:"true"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "os", "env", "setenv", p.Name); err != nil {
		return nil, err
	}

	m.mu.Lock()
	if m.env == nil {
		m.env = make(map[string]string)
	}
	targetKey := p.Name
	if runtime.GOOS == "windows" {
		for k := range m.env {
			if strings.EqualFold(k, p.Name) {
				targetKey = k
				break
			}
		}
	}
	m.env[targetKey] = p.Value
	isolated := m.isolatedEnv
	m.mu.Unlock()

	if !isolated {
		if err := os.Setenv(p.Name, p.Value); err != nil {
			return nil, err
		}
	}
	return starlark.None, nil
}

func buildEnvSlice(base []string, overrides map[string]string) []string {
	dedup := make(map[string]string, len(base)+len(overrides))
	normalizeKey := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	for _, entry := range base {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		dedup[normalizeKey(k)] = entry
	}
	for k, v := range overrides {
		dedup[normalizeKey(k)] = k + "=" + v
	}
	out := make([]string, 0, len(dedup))
	for _, entry := range dedup {
		out = append(out, entry)
	}
	slices.Sort(out)
	return out
}

func getPathEnv(m map[string]string) (string, bool) {
	if val, ok := m["PATH"]; ok {
		return val, true
	}
	if runtime.GOOS == "windows" {
		for k, v := range m {
			if strings.EqualFold(k, "PATH") {
				return v, true
			}
		}
	}
	return "", false
}
