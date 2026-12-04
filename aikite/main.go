package main

import (
	"os"

	aicmd "github.com/project-starkite/starkite/aikite/cmd"
	"github.com/project-starkite/starkite/aikite/loader"
	corecmd "github.com/project-starkite/starkite/basekite/cmd"
)

func main() {
	exitCode := corecmd.ExecuteWithOptions(corecmd.ExecuteOptions{
		Edition:                 "ai",
		NewRegistry:             loader.NewAIRegistry,
		RegisterEditionCommands: aicmd.Register,
	})
	os.Exit(exitCode)
}
