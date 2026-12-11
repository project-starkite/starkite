package containers

import (
	"context"
	"fmt"

	"github.com/project-starkite/starkite/libkite"
	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
)

// Client is the Starlark wrapper for EngineClient.
type Client struct {
	engine     *EngineClient
	socketPath string
	config     *libkite.ModuleConfig
}

var _ starlark.Value = (*Client)(nil)
var _ starlark.HasAttrs = (*Client)(nil)

func (c *Client) String() string {
	endpoint := ""
	if c.engine != nil {
		endpoint = c.engine.Endpoint().String()
	}
	return fmt.Sprintf("<containers.Client endpoint=%q>", endpoint)
}
func (c *Client) Type() string          { return "containers.Client" }
func (c *Client) Freeze()               {}
func (c *Client) Truth() starlark.Bool  { return true }
func (c *Client) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: containers.Client") }

func (c *Client) isDryRun() bool {
	return c.config != nil && c.config.DryRun
}

func (c *Client) AttrNames() []string {
	return libkite.AttrNamesWithTry(
		[]string{"endpoint", "socket"},
		[]string{
			"create", "delete", "exec", "get", "image_build",
			"image_inspect", "image_list", "image_pull", "image_remove",
			"inspect", "list", "logs", "ping", "port", "prune", "remove",
			"restart", "run", "start", "stop", "version", "wait",
		},
	)
}

func (c *Client) Attr(name string) (starlark.Value, error) {
	if v, handled, err := libkite.TryAttr("containers.Client", name, c.methodBuiltin); handled {
		return v, err
	}

	switch name {
	case "endpoint":
		if c.engine == nil {
			return starlark.String(""), nil
		}
		return starlark.String(c.engine.Endpoint().String()), nil
	case "socket":
		return starlark.String(c.socketPath), nil
	}

	if b := c.methodBuiltin(name); b != nil {
		return b, nil
	}
	return nil, nil
}

func (c *Client) methodBuiltin(name string) *starlark.Builtin {
	switch name {
	case "ping":
		return starlark.NewBuiltin("Client.ping", c.pingFn)
	case "version":
		return starlark.NewBuiltin("Client.version", c.versionFn)
	case "create":
		return starlark.NewBuiltin("Client.create", c.createFn)
	case "run":
		return starlark.NewBuiltin("Client.run", c.runFn)
	case "get":
		return starlark.NewBuiltin("Client.get", c.getFn)
	case "list":
		return starlark.NewBuiltin("Client.list", c.listFn)
	case "start":
		return starlark.NewBuiltin("Client.start", c.startFn)
	case "stop":
		return starlark.NewBuiltin("Client.stop", c.stopFn)
	case "restart":
		return starlark.NewBuiltin("Client.restart", c.restartFn)
	case "delete":
		return starlark.NewBuiltin("Client.delete", c.deleteFn)
	case "remove":
		return starlark.NewBuiltin("Client.remove", c.deleteFn)
	case "wait":
		return starlark.NewBuiltin("Client.wait", c.waitFn)
	case "inspect":
		return starlark.NewBuiltin("Client.inspect", c.inspectFn)
	case "port":
		return starlark.NewBuiltin("Client.port", c.portFn)
	case "exec":
		return starlark.NewBuiltin("Client.exec", c.execFn)
	case "logs":
		return starlark.NewBuiltin("Client.logs", c.logsFn)
	case "image_list":
		return starlark.NewBuiltin("Client.image_list", c.imageListFn)
	case "image_pull":
		return starlark.NewBuiltin("Client.image_pull", c.imagePullFn)
	case "image_inspect":
		return starlark.NewBuiltin("Client.image_inspect", c.imageInspectFn)
	case "image_remove":
		return starlark.NewBuiltin("Client.image_remove", c.imageRemoveFn)
	case "image_build":
		return starlark.NewBuiltin("Client.image_build", c.imageBuildFn)
	case "prune":
		return starlark.NewBuiltin("Client.prune", c.pruneFn)
	default:
		return nil
	}
}

func (c *Client) getContext(thread *starlark.Thread) context.Context {
	return libkite.ThreadContext(thread)
}

// pingFn implements client.ping() -> bool
func (c *Client) pingFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "containers", "read", "ping", c.socketPath); err != nil {
		return starlark.False, err
	}

	ctx := c.getContext(thread)
	ok, err := c.engine.Ping(ctx)
	if err != nil {
		return starlark.False, err
	}
	return starlark.Bool(ok), nil
}

// versionFn implements client.version() -> dict
func (c *Client) versionFn(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs); err != nil {
		return nil, err
	}

	if err := libkite.Check(thread, "containers", "read", "version", c.socketPath); err != nil {
		return nil, err
	}

	ctx := c.getContext(thread)
	vData, err := c.engine.Version(ctx)
	if err != nil {
		return nil, err
	}

	return startype.Go[any](vData).ToStarlarkValue()
}
