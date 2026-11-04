// botsteam-remote is a stateless SSH stdio helper, not a remote control server.
package main

import (
	"botsteam/internal/remotessh"
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "sudo-exec" {
		os.Exit(remotessh.RunSudoExec(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	if len(os.Args) < 2 || os.Args[1] != "serve" {
		fmt.Fprintln(os.Stderr, "usage: botsteam-remote serve --install ABSOLUTE_PRIVATE_PATH --nonce HEX")
		os.Exit(2)
	}
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	install := flags.String("install", "", "private installation directory")
	nonce := flags.String("nonce", "", "connection attempt nonce")
	if flags.Parse(os.Args[2:]) != nil || flags.NArg() != 0 {
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if e := remotessh.ServeHelper(ctx, remotessh.HelperOptions{NativePath: *install, Nonce: *nonce, Stdin: os.Stdin, Stdout: os.Stdout}); e != nil {
		fmt.Fprintln(os.Stderr, "remote helper failed (no cleanup confirmation)")
		os.Exit(1)
	}
}
