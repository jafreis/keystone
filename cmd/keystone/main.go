package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/jafreis/keystone/internal/config"
	"github.com/jafreis/keystone/internal/discovery"
)

const discoveryUsage = `Usage:
  keystone discover [--repo <directory>] --validate-only
  keystone discover [--repo <directory>] --head <sha> --destination <sha> \
    --bazel <path> --target-determinator <path> --manifest <new file> \
    [--repository-id <id>]

Validate the repository-local keystone.yaml without invoking discovery tools.
The repository defaults to the current directory.

Without --validate-only, discovery resolves the pinned head and destination,
runs the pinned Bazel and Target Determinator in a disposable checkout of the
head and writes one selection manifest at a new path. The manifest is never
replaced. On success stdout holds one JSON receipt. Stderr reports the
resolved revisions before any tool runs. Exit codes: 0 written, 1 discovery
failed or canceled, 2 usage error.
`

// hostToolchain supplies the trusted tool pins for this build. Tests replace it
// so they can use fake binaries without network access or Bazel.
var hostToolchain = func() (discovery.Toolchain, error) {
	return discovery.PinnedToolchain(runtime.GOOS, runtime.GOARCH)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := runWithContext(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(args []string, stdout, stderr io.Writer) int {
	return runWithContext(context.Background(), args, stdout, stderr)
}

func runWithContext(ctx context.Context, args []string, stdout, stderr io.Writer) int {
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
	flags.Usage = func() {}
	repository := "."
	validateOnly := false
	var execution executionOptions
	execution.repositoryID = "local"
	flags.StringVar(&repository, "repo", repository, "repository directory containing keystone.yaml")
	flags.BoolVar(&validateOnly, "validate-only", false, "validate configuration without running discovery")
	flags.StringVar(&execution.head, "head", "", "pinned head revision (full object ID)")
	flags.StringVar(&execution.destination, "destination", "", "pinned pull-request destination revision (full object ID)")
	flags.StringVar(&execution.bazel, "bazel", "", "absolute path to the pinned Bazel binary")
	flags.StringVar(&execution.targetDeterminator, "target-determinator", "", "absolute path to the pinned Target Determinator binary")
	flags.StringVar(&execution.manifest, "manifest", "", "new file that receives the selection manifest")
	flags.StringVar(&execution.repositoryID, "repository-id", execution.repositoryID, "repository identity recorded in the manifest")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(stdout, discoveryUsage)
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		writeUsageError(stderr, fmt.Sprintf("unexpected argument %q", flags.Arg(0)))
		return 2
	}
	repositoryIDSet := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "repository-id" {
			repositoryIDSet = true
		}
	})

	if validateOnly {
		if execution.any() || repositoryIDSet {
			writeUsageError(stderr, "--validate-only cannot be combined with execution flags")
			return 2
		}
		return validateDiscovery(repository, stdout, stderr)
	}
	if message := execution.missing(); message != "" {
		writeUsageError(stderr, message)
		return 2
	}
	if err := discovery.ValidateRepositoryID(execution.repositoryID); err != nil {
		writeUsageError(stderr, fmt.Sprintf("--repository-id is invalid: %s", err))
		return 2
	}
	return executeDiscovery(ctx, repository, execution, stdout, stderr)
}

type executionOptions struct {
	head               string
	destination        string
	bazel              string
	targetDeterminator string
	manifest           string
	repositoryID       string
}

func (o executionOptions) any() bool {
	return o.head != "" || o.destination != "" || o.bazel != "" || o.targetDeterminator != "" || o.manifest != ""
}

func (o executionOptions) missing() string {
	switch {
	case o.head == "":
		return "--head is required"
	case o.destination == "":
		return "--destination is required"
	case o.bazel == "":
		return "--bazel is required"
	case o.targetDeterminator == "":
		return "--target-determinator is required"
	case o.manifest == "":
		return "--manifest is required"
	}
	return ""
}

func validateDiscovery(repository string, stdout, stderr io.Writer) int {
	discoveryConfig, err := config.LoadDiscoveryConfig(repository)
	if err != nil {
		fmt.Fprintf(stderr, "keystone: %s\n", err)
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

// executeDiscovery runs one pull-request selection. The head configuration is
// read from the scratch checkout inside Select, so uncommitted edits in the
// working tree do not affect the result.
func executeDiscovery(ctx context.Context, repository string, options executionOptions, stdout, stderr io.Writer) int {
	if _, err := os.Lstat(options.manifest); err == nil {
		fmt.Fprintf(stderr, "keystone: manifest %s already exists\n", options.manifest)
		return 1
	}
	directory := filepath.Dir(options.manifest)
	if info, err := os.Stat(directory); err != nil || !info.IsDir() {
		fmt.Fprintf(stderr, "keystone: manifest directory %s is not usable\n", directory)
		return 1
	}
	toolchain, err := hostToolchain()
	if err != nil {
		fmt.Fprintf(stderr, "keystone: discovery execution unavailable: %s\n", err)
		return 1
	}
	manifest, err := discovery.Select(ctx, discovery.SelectRequest{
		RepositoryID:           options.repositoryID,
		RepositoryDir:          repository,
		HeadSHA:                options.head,
		DestinationSHA:         options.destination,
		BazelPath:              options.bazel,
		TargetDeterminatorPath: options.targetDeterminator,
		Toolchain:              toolchain,
		Resolved: func(resolution discovery.ResolutionResult) {
			base := "none"
			if resolution.Outcome == discovery.OutcomeUsableBase {
				base = resolution.BaseSHA
			}
			fmt.Fprintf(stderr, "keystone: resolved head %s base %s reason %s\n", options.head, base, resolution.Reason)
		},
		Warning: func(message string) {
			fmt.Fprintf(stderr, "keystone: warning: %s\n", message)
		},
		FullScopeDiagnostic: func(reason discovery.SelectionReason, diagnostic string) {
			fmt.Fprintf(stderr, "keystone: full scope %s: %s\n", reason, diagnostic)
		},
	})
	if err != nil {
		fmt.Fprintf(stderr, "keystone: %s\n", err)
		return 1
	}
	digest, err := discovery.WriteManifest(options.manifest, manifest)
	if err != nil {
		fmt.Fprintf(stderr, "keystone: %s\n", err)
		return 1
	}
	receipt := struct {
		Manifest string `json:"manifest"`
		SHA256   string `json:"sha256"`
		Mode     string `json:"mode"`
		Reason   string `json:"reason"`
		Count    int    `json:"count"`
	}{
		Manifest: options.manifest,
		SHA256:   digest,
		Mode:     manifest.Selection.Mode,
		Reason:   manifest.Selection.Reason,
		Count:    len(manifest.Selection.Labels),
	}
	if err := json.NewEncoder(stdout).Encode(receipt); err != nil {
		fmt.Fprintf(stderr, "keystone: cannot write receipt: %s\n", err)
		return 1
	}
	return 0
}

func writeUsageError(stderr io.Writer, message string) {
	fmt.Fprintf(stderr, "keystone: %s\n%s", message, discoveryUsage)
}
