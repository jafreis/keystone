package discovery

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// scopeOutputLimit bounds the compatible scope listing. A truncated listing
	// would make valid selection labels look out of scope, so it is never used.
	scopeOutputLimit = 16 * 1024 * 1024
	shutdownOutput   = 4 * 1024
)

// The two starlark expressions below match the compatible-target queries that
// Target Determinator issues, so Keystone's scope agrees with the labels TD can
// print. Non-alias targets keep their label. An alias keeps its own label. Both
// are dropped when the target carries an incompatible platform provider.
const (
	nonAliasScopeExpr = `target.label if "IncompatiblePlatformProvider" not in (providers(target) or []) else ""`
	aliasScopeExpr    = `repr(target).split(" ")[2] if "IncompatiblePlatformProvider" not in (providers(target) or []) else ""`
)

// bazelEnvironment is the common Bazel invocation for the scope query, the
// Target Determinator run and the shutdown. Every call uses the same output user
// root, so shutdown reaches the server that the run started.
type bazelEnvironment struct {
	Binary        string
	Workspace     string
	OutputRoot    string
	Env           []string
	Platform      string
	AnalysisFlags []string
}

func (e bazelEnvironment) startupArgs() []string {
	return []string{"--ignore_all_rc_files", "--output_user_root=" + e.OutputRoot}
}

// queryOptions returns the platform and analysis flags, which must match the
// build and the comparison.
func (e bazelEnvironment) queryOptions() []string {
	options := make([]string, 0, len(e.AnalysisFlags)+1)
	if e.Platform != "" && e.Platform != "host" {
		options = append(options, "--platforms="+e.Platform)
	}
	return append(options, e.AnalysisFlags...)
}

// compatibleScope returns the sorted compatible labels for scope at the checked
// out head, together with the same labels as a set. Any query failure, malformed
// line, truncated listing or empty result fails. Discovery cannot prove the
// scope without this, so it cannot fall back to the full scope.
func compatibleScope(ctx context.Context, env bazelEnvironment, scope string, timeout time.Duration) ([]string, map[string]struct{}, error) {
	queryContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	nonAlias, err := runScopeQuery(queryContext, env, scope+" - kind(alias, "+scope+")", nonAliasScopeExpr)
	if err != nil {
		return nil, nil, err
	}
	aliases, err := runScopeQuery(queryContext, env, "kind(alias, "+scope+")", aliasScopeExpr)
	if err != nil {
		return nil, nil, err
	}
	first, err := parseScopeOutput(nonAlias.Stdout, nonAlias.StdoutTruncated)
	if err != nil {
		return nil, nil, err
	}
	second, err := parseScopeOutput(aliases.Stdout, aliases.StdoutTruncated)
	if err != nil {
		return nil, nil, err
	}
	set := make(map[string]struct{}, len(first)+len(second))
	for _, label := range append(first, second...) {
		set[label] = struct{}{}
	}
	if len(set) == 0 {
		return nil, nil, errors.New("compatible head scope is empty")
	}
	labels := make([]string, 0, len(set))
	for label := range set {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	return labels, set, nil
}

func runScopeQuery(ctx context.Context, env bazelEnvironment, query, expression string) (CommandResult, error) {
	args := append(env.startupArgs(), "cquery")
	args = append(args, env.queryOptions()...)
	args = append(args, "--output=starlark", "--starlark:expr="+expression, query)
	result := runProcess(ctx, processSpec{
		Binary:     env.Binary,
		Args:       args,
		Dir:        env.Workspace,
		Env:        env.Env,
		MaxStdout:  scopeOutputLimit,
		MaxStderr:  shutdownOutput,
		StderrTail: toolDiagnosticTail,
	})
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if result.Err != nil || result.ExitCode != 0 {
		return result, toolFailure(result, "scope query")
	}
	return result, nil
}

// parseScopeOutput reads one starlark listing. A blank line is an incompatible
// target and is skipped. Every other line must be a valid main-repository label.
// Unlike selection output, a blank line is not an error here.
func parseScopeOutput(output []byte, truncated bool) ([]string, error) {
	if truncated {
		return nil, errors.New("scope listing exceeded its limit")
	}
	if len(output) == 0 {
		return nil, nil
	}
	if !utf8.Valid(output) || strings.ContainsRune(string(output), '\r') {
		return nil, errors.New("scope listing is not clean UTF-8 text")
	}
	if output[len(output)-1] != '\n' {
		return nil, errors.New("scope listing does not end with a newline")
	}
	var labels []string
	for index, line := range strings.Split(string(output[:len(output)-1]), "\n") {
		if line == "" {
			continue
		}
		label, err := normalizeSelectionLabel(line)
		if err != nil {
			return nil, fmt.Errorf("scope line %d: %w", index+1, err)
		}
		labels = append(labels, label)
	}
	return labels, nil
}

// shutdownBazel stops the server for env's output root. Bazel runs in its own
// session, so killing the Target Determinator process group does not stop it.
// The caller also removes the output root, which makes the server exit. The
// timeout bounds the whole stop, and the caller supplies it.
func shutdownBazel(ctx context.Context, env bazelEnvironment, timeout time.Duration) error {
	shutdownContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := append(env.startupArgs(), "shutdown")
	result := runProcess(shutdownContext, processSpec{
		Binary:     env.Binary,
		Args:       args,
		Dir:        env.Workspace,
		Env:        env.Env,
		MaxStdout:  shutdownOutput,
		MaxStderr:  shutdownOutput,
		StderrTail: toolDiagnosticTail,
	})
	if result.Err != nil || result.ExitCode != 0 {
		return toolFailure(result, "bazel shutdown")
	}
	return nil
}
