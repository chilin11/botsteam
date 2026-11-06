// sample-plugin is a portable example, not a second agent or plugin host.
package main

import (
	"fmt"
	"os"

	"botsteam/internal/sampleplugin"
)

func main() {
	var err error
	if len(os.Args) != 2 {
		err = fmt.Errorf("usage: sample-plugin text|json|--mcp")
	} else {
		switch os.Args[1] {
		case "--mcp":
			err = sampleplugin.MCP(os.Stdin, os.Stdout)
		case "text", "json":
			err = sampleplugin.Native(os.Stdin, os.Stdout, os.Args[1])
		default:
			err = fmt.Errorf("usage: sample-plugin text|json|--mcp")
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
