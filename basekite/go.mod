module github.com/project-starkite/starkite/basekite

go 1.26.0

require (
	github.com/M31-Labs/starlsp v0.4.1-0.20261203165919-bb608c779b7b
	github.com/fsnotify/fsnotify v1.9.0
	github.com/project-starkite/starkite/libkite v0.0.0
	github.com/project-starkite/starkite/libkite/lsp v0.0.0
	github.com/spf13/cobra v1.10.2
	github.com/spf13/pflag v1.0.10
	go.starlark.net v0.0.0-20260326113308-fadfc96def35
	go.uber.org/goleak v1.3.0
	gopkg.in/yaml.v3 v3.0.1
)

require (
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/ebitengine/purego v0.10.2 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/ncruces/go-strftime v1.0.0 // indirect
	github.com/odvcencio/gotreesitter v1.0.0-rc.2 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/vladimirvivien/startype v0.7.1 // indirect
	golang.org/x/crypto v0.60.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/term v0.48.0 // indirect
	modernc.org/libc v1.72.3 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.11.0 // indirect
	modernc.org/sqlite v1.52.0 // indirect
)

replace (
	github.com/project-starkite/starkite/libkite => ../libkite
	github.com/project-starkite/starkite/libkite/lsp => ../libkite/lsp
)
