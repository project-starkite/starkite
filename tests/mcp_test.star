# mcp_test.star - Offline validation and surface tests for the mcp module

def _sample_tool(query):
    """Sample tool for validation checks."""
    return query

def test_mcp_namespace():
    """Verify expected functions and try_ variants exist on the mcp module."""
    members = dir(mcp)
    for name in ["serve", "connect", "try_serve", "try_connect"]:
        assert(name in members, "missing mcp." + name)

def test_mcp_serve_validation():
    """Verify mcp.try_serve rejects invalid arguments before starting a server."""
    res = mcp.try_serve("unexpected-positional")
    assert(not res.ok, "positional arg must fail")
    assert("keyword" in res.error, "unexpected error: " + res.error)

    res = mcp.try_serve(port=-1)
    assert(not res.ok, "negative port must fail")
    assert("non-negative" in res.error, "unexpected error: " + res.error)

    res = mcp.try_serve(port=70000)
    assert(not res.ok, "out-of-range port must fail")
    assert("65535" in res.error, "unexpected error: " + res.error)

    res = mcp.try_serve(port=8443, tls_cert="/tmp/cert.pem")
    assert(not res.ok, "partial tls_cert without tls_key must fail")
    assert("tls_cert" in res.error, "unexpected error: " + res.error)

    res = mcp.try_serve(port=8443, tls_key="/tmp/key.pem")
    assert(not res.ok, "partial tls_key without tls_cert must fail")
    assert("tls_key" in res.error, "unexpected error: " + res.error)

    for bad_kwargs in [
        {"host": "127.0.0.1"},
        {"path": "/mcp"},
        {"tls_cert": "/tmp/cert.pem", "tls_key": "/tmp/key.pem"},
    ]:
        res = mcp.try_serve(**bad_kwargs)
        assert(not res.ok, "HTTP/TLS kwarg without port must fail")
        assert("port" in res.error, "unexpected error: " + res.error)

    res = mcp.try_serve(port=8080, path="no-leading-slash")
    assert(not res.ok, "path without leading slash must fail")
    assert("'/' " in res.error or "start with '/'" in res.error, "unexpected error: " + res.error)

    res = mcp.try_serve(tools=["not-callable"])
    assert(not res.ok, "non-callable tool entry must fail")

    res = mcp.try_serve(tools=[_sample_tool], port=-5)
    assert(not res.ok, "invalid port alongside valid tools must fail")

    res = mcp.try_serve(resources="not-a-dict")
    assert(not res.ok, "non-dict resources must fail")
    assert("dict" in res.error, "unexpected error: " + res.error)

    res = mcp.try_serve(resources={"uri://demo": 123})
    assert(not res.ok, "non-callable resource handler must fail")
    assert("callable" in res.error, "unexpected error: " + res.error)

    res = mcp.try_serve(prompts="not-a-dict")
    assert(not res.ok, "non-dict prompts must fail")
    assert("dict" in res.error, "unexpected error: " + res.error)

    res = mcp.try_serve(prompts={"greeting": "not-callable"})
    assert(not res.ok, "non-callable prompt handler must fail")
    assert("callable" in res.error, "unexpected error: " + res.error)

def test_mcp_connect_validation():
    """Verify mcp.try_connect rejects invalid transports and timeouts."""
    res = mcp.try_connect()
    assert(not res.ok, "0 args must fail")
    assert("1 positional" in res.error, "unexpected error: " + res.error)

    res = mcp.try_connect("http://127.0.0.1:1/mcp", "extra")
    assert(not res.ok, "2 positional args must fail")
    assert("1 positional" in res.error, "unexpected error: " + res.error)

    res = mcp.try_connect(42)
    assert(not res.ok, "int transport must fail")

    res = mcp.try_connect([])
    assert(not res.ok, "empty command list must fail")
    assert("empty" in res.error, "unexpected error: " + res.error)

    res = mcp.try_connect(["   "])
    assert(not res.ok, "blank executable must fail")
    assert("empty" in res.error, "unexpected error: " + res.error)

    res = mcp.try_connect(["cmd", 123])
    assert(not res.ok, "non-string command arg must fail")
    assert("string" in res.error, "unexpected error: " + res.error)

    res = mcp.try_connect("ftp://example.com/mcp")
    assert(not res.ok, "non-http URL scheme must fail")
    assert("http://" in res.error, "unexpected error: " + res.error)

    res = mcp.try_connect("http://127.0.0.1:1/mcp", timeout="notaduration")
    assert(not res.ok, "invalid timeout duration must fail")
    assert("timeout" in res.error, "unexpected error: " + res.error)
