package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/jafreis/keystone/internal/config"
)

const discoveryUsage = `Usage:
  keystone discover [--repo <directory>] --validate-only

Validate the repository-local keystone.yaml without invoking discovery tools.
The repository defaults to the current directory. Without --validate-only,
execution is reported unavailable until the discovery adapter is installed.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		writeUsageError(stderr, "a command is required")
		return 2
	}
	if args[0] == "--help" || args[0] == "-h" {
		_, _ = io.WriteString(stdout, discoveryUsage)
		return 0
	}
	if args[0] != "discover" {
		writeUsageError(stderr, fmt.Sprintf("unknown command %q", args[0]))
		return 2
	}

	flags := flag.NewFlagSet("keystone discover", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { _, _ = io.WriteString(stderr, discoveryUsage) }
	repository := "."
	validateOnly := false
	flags.StringVar(&repository, "repo", repository, "repository directory containing keystone.yaml")
	flags.BoolVar(&validateOnly, "validate-only", false, "validate configuration without running discovery")
	for _, arg := range args[1:] {
		if arg == "--help" || arg == "-h" {
			_, _ = io.WriteString(stdout, discoveryUsage)
			return 0
		}
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		writeUsageError(stderr, fmt.Sprintf("unexpected argument %q", flags.Arg(0)))
		return 2
	}

	discoveryConfig, err := config.LoadDiscoveryConfig(repository)
	if err != nil {
		fmt.Fprintf(stderr, "keystone: %s\n", err)
		return 1
	}
	if !validateOnly {
		_, _ = io.WriteString(stderr, "keystone: discovery execution unavailable: adapter not implemented\n")
		return 1
	}

	response := struct {
		Validated bool                   `json:"validated"`
		Config    config.DiscoveryConfig `json:"config"`
	}{
		Validated: true,
		Config:    discoveryConfig,
	}
	if err := json.NewEncoder(stdout).Encode(response); err != nil {
		fmt.Fprintf(stderr, "keystone: cannot write validation result: %s\n", err)
		return 1
	}
	return 0
}

func writeUsageError(stderr io.Writer, message string) {
	fmt.Fprintf(stderr, "keystone: %s\n%s", message, discoveryUsage)
}
