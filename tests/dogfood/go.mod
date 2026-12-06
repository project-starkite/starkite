module github.com/project-starkite/starkite/tests/dogfood

go 1.26.0

require (
	github.com/project-starkite/starkite/libkite v0.0.0
	go.starlark.net v0.0.0-20260326113308-fadfc96def35
	gopkg.in/yaml.v3 v3.0.1
)

require (
	github.com/ebitengine/purego v0.10.2 // indirect
	github.com/kr/text v0.2.0 // indirect
	github.com/vladimirvivien/startype v0.7.1 // indirect
	golang.org/x/sys v0.50.0 // indirect
)

replace github.com/project-starkite/starkite/libkite => ../../libkite
