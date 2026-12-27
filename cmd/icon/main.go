// Command icon runs an Icon program directly from its source file.
package main

import (
	"os"

	"github.com/goslogan/go-icon/internal/icont"
)

func main() { os.Exit(icont.Main(os.Args, true)) }
