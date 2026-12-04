// Binary kite is the all-in-one starkite edition: base + cloud + ai modules
// and the embedded language server in one binary. Lean editions (kitecmd,
// kitecloud, kiteai) remain available for focused distributions.
package main

import (
	"os"

	corecmd "github.com/project-starkite/starkite/basekite/cmd"
	allcmd "github.com/project-starkite/starkite/kite/cmd"
	"github.com/project-starkite/starkite/kite/loader"
)

func main() {
	os.Exit(corecmd.ExecuteWithOptions(corecmd.ExecuteOptions{
		Edition:                 "all",
		NewRegistry:             loader.NewAllRegistry,
		RegisterEditionCommands: allcmd.Register,
	}))
}
