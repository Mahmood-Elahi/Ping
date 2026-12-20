// Command check-secrets keeps the established Go CLI for the offline scanner.
package main

import (
	_ "embed"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

//go:embed scan.mjs
var scanner string

func main() {
	tracked := flag.Bool("tracked", false, "exclude untracked files")
	all := flag.Bool("history", false, "also check blobs reachable from local refs")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "secret scan could not finish")
		os.Exit(2)
	}
	args := []string{"--input-type=module", "-"}
	if *tracked {
		args = append(args, "--tracked")
	}
	if *all {
		args = append(args, "--history")
	}
	cmd := exec.Command("node", args...)
	cmd.Stdin = strings.NewReader(scanner)
	cmd.Env = []string{}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(key, "NODE_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if e, ok := err.(*exec.ExitError); ok && e.ExitCode() > 0 {
			os.Exit(e.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "secret scan could not finish")
		os.Exit(2)
	}
}
