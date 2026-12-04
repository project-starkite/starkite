package main

import (
	"os"

	corecmd "github.com/project-starkite/starkite/basekite/cmd"
	cloudcmd "github.com/project-starkite/starkite/cloudkite/cmd"
	"github.com/project-starkite/starkite/cloudkite/loader"
)

func main() {
	exitCode := corecmd.ExecuteWithOptions(corecmd.ExecuteOptions{
		Edition:                 "cloud",
		NewRegistry:             loader.NewCloudRegistry,
		RegisterEditionCommands: cloudcmd.Register,
	})
	os.Exit(exitCode)
}
