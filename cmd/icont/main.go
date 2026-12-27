// Command icont translates Icon programs and links them to make executable
// files. If it is called icon, it runs a program directly instead.
package main

import (
	"os"

	"github.com/goslogan/go-icon/internal/icont"
)

func main() { os.Exit(icont.Main(os.Args, false)) }
