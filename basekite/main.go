package main

import (
	"os"

	"github.com/project-starkite/starkite/basekite/cmd"
)

func main() {
	exitCode := cmd.ExecuteWithOptions(cmd.ExecuteOptions{
		Edition: "base",
	})
	os.Exit(exitCode)
}
