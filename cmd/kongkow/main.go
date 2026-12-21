// Command kongkow keeps posts and the channels they go to on this
// computer, for people and AI agents.
package main

import (
	"os"

	"github.com/sgnd/kongkow/internal/cli"
)

func main() { os.Exit(cli.Execute()) }
