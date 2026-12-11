// Package mcp provides a Starlark module for the Model Context Protocol
// (server and client over stdio and HTTP/TLS).
package mcp

import (
	"sync"

	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
)

// ModuleName is the Starlark namespace for this module: `mcp`.
const ModuleName libkite.ModuleName = "mcp"

type Module struct {
	loadOnce sync.Once
	module   starlark.Value
	mcfg     *libkite.ModuleConfig
}

func New() *Module { return &Module{} }

func (m *Module) Name() libkite.ModuleName     { return ModuleName }
func (m *Module) Description() string          { return "mcp provides Model Context Protocol server + client" }
func (m *Module) Aliases() starlark.StringDict { return nil }
func (m *Module) FactoryMethod() string        { return "" }

var _ libkite.TypedModule = (*Module)(nil)

// ExportedTypes implements libkite.TypedModule.
func (m *Module) ExportedTypes() []libkite.TypeDescriptor {
	return []libkite.TypeDescriptor{
		{
			Name:  "mcp.client",
			Doc:   "Connected MCP client session returned by mcp.connect().",
			Value: &MCPClient{},
			Returns: map[string]string{
				"tools": "mcp.tools",
				"call":  "mcp.result",
			},
		},
		{
			Name:  "mcp.tools",
			Doc:   "Dynamic namespace and iterable of tools discovered on a connected MCP server.",
			Value: &MCPToolsNamespace{},
		},
		{
			Name:  "mcp.client_tool",
			Doc:   "Callable handle representing a remote tool discovered via client.tools.",
			Value: &MCPTool{},
		},
		{
			Name:  "mcp.result",
			Doc:   "Result returned from calling a remote MCP tool.",
			Value: &MCPResult{},
		},
	}
}

func (m *Module) Load(mcfg *libkite.ModuleConfig) (starlark.StringDict, error) {
	m.loadOnce.Do(func() {
		m.mcfg = mcfg
		m.module = libkite.NewTryModule(string(ModuleName), starlark.StringDict{
			"serve":   starlark.NewBuiltin("mcp.serve", m.serveBuiltin),
			"connect": starlark.NewBuiltin("mcp.connect", m.connectBuiltin),
		})
	})
	return starlark.StringDict{string(ModuleName): m.module}, nil
}
