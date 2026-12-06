package lsp

import (
	"testing"

	"github.com/M31-Labs/starlsp"
	"go.starlark.net/syntax"

	"github.com/project-starkite/starkite/libkite/loader"
)

// FuzzInferStructs exercises LSP tolerant parsing, struct schema inference, and
// bounded cache eviction against arbitrary Starlark buffers and expressions.
func FuzzInferStructs(f *testing.F) {
	f.Add("cfg = struct(host='db', port=5432)\n", "cfg")
	f.Add("def mk():\n    return struct(a=fs.path('/tmp'), b=struct(c=1))\nx = mk().b.\n", "mk().b")
	f.Add("a = b\nb = a\n", "a")
	f.Add("s = struct(x=1) + struct(y=2)\n", "s")
	f.Add("def broken(\n", "struct(k=1)")

	host := NewHost(loader.NewDefaultRegistry)
	host.build()

	f.Fuzz(func(t *testing.T, src, exprStr string) {
		if len(src) > 16<<10 || len(exprStr) > 2<<10 {
			return
		}

		var docMod *parsedModule
		if file, _ := parseTolerant("fuzz.star", []byte(src)); file != nil {
			docMod = buildParsedModule("fuzz.star", file, true)
		}

		var resolve func(sub string) (string, bool)
		resolve = func(sub string) (string, bool) {
			return host.ResolveType(starlsp.TypeRequest{
				Expr:    sub,
				Resolve: resolve,
			})
		}

		if owner, ok := resolve(exprStr); ok {
			for _, m := range host.Members(owner) {
				_, _ = host.Document(owner, m.Name)
			}
		}

		if docMod != nil {
			if expr, err := (&syntax.FileOptions{}).ParseExpr("", exprStr, 0); err == nil {
				ctx := &inferContext{
					mod:         docMod,
					useFallback: true,
					visited:     make(map[string]bool),
					resolveCB:   resolve,
				}
				val := host.inferExpr(expr, ctx)
				if val.valueOwner != "" {
					for _, m := range host.Members(val.valueOwner) {
						_, _ = host.Document(val.valueOwner, m.Name)
					}
				}
			}
		}

		host.mu.RLock()
		nStructs := len(host.structs)
		host.mu.RUnlock()
		if nStructs > maxStructSchemas {
			t.Fatalf("struct schema cache exceeded maxStructSchemas (%d > %d)", nStructs, maxStructSchemas)
		}
	})
}
