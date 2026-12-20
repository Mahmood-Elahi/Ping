// Command ci-report supplies the exact registry to the offline CI renderer.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/Mahmood-Elahi/Ping/internal/ping"
)

func main() {
	targets, err := ping.Registry("config", true, true)
	companies := map[string]string{}
	for _, t := range targets {
		companies[t.Name] = t.Family()
	}
	if err == nil {
		var header bytes.Buffer
		err = json.NewEncoder(&header).Encode(companies)
		if err == nil {
			cmd := exec.Command("node", "cmd/tools/ci-report.mjs")
			cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
			cmd.Stdin = io.MultiReader(&header, io.LimitReader(os.Stdin, 2048*4096+1))
			cmd.Stdout = os.Stdout
			err = cmd.Run()
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "CI report incomplete")
		os.Exit(1)
	}
}
