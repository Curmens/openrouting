// Command openroute routes coding tasks to the agent CLIs you subscribe to.
package main

import (
	"os"

	"openrouting/internal/cli"
	"openrouting/internal/runner"
)

func main() {
	runner.HandleSignals()
	os.Exit(cli.Main(os.Args[1:]))
}
