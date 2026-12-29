// pouch is both the command-line tool and, as "pouch server run", the
// server.
package main

import (
	"os"

	"github.com/slashtechno/pouch/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
