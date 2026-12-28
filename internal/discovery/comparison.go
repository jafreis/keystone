package discovery

import (
	"context"
	"errors"
	"time"
)

const (
	// labelOutputLimit bounds Target Determinator stdout. Hitting it marks the
	// output as truncated, so no label from that run is used.
	labelOutputLimit = 16 * 1024 * 1024
	// comparisonDiagnosticLimit bounds Target Determinator stderr. Stderr is
	// only logged, so its overflow never affects a selection.
	comparisonDiagnosticLimit = 64 * 1024
)

// comparisonSpec describes one Target Determinator run. Environment supplies
// the Bazel binary and the startup and analysis options shared with the scope
// query. WorkingDirectory is the workspace root inside the scratch checkout.
type comparisonSpec struct {
	TargetDeterminator string
	Environment        bazelEnvironment
	WorkingDirectory   string
	Scope              string
	BaseSHA            string
	Timeout            time.Duration
	OutputLimit        int
	ScopeLabels        map[string]struct{}
}

// comparisonResult holds usable labels, or the reason a full selection is
// needed instead. Reason is empty only when Labels came from a clean run.
type comparisonResult struct {
	Labels     []string
	Reason     SelectionReason
	Diagnostic string
}

// targetDeterminatorArguments builds the argument vector passed without a
// shell. Startup and query options use the flag forms that Target Determinator
// accepts, and the base SHA is its single positional argument.
func targetDeterminatorArguments(spec comparisonSpec) []string {
	args := []string{
		"-working-directory", spec.WorkingDirectory,
		"-bazel", spec.Environment.Binary,
		"-targets", spec.Scope,
		"-nocache_results",
		"-before-query-error-behavior", "fatal",
	}
	for _, option := range spec.Environment.startupArgs() {
		args = append(args, "-bazel-startup-opts", option)
	}
	for _, option := range spec.Environment.queryOptions() {
		args = append(args, "-bazel-opts", option)
	}
	return append(args, spec.BaseSHA)
}

// runComparison runs Target Determinator at the base and validates its output
// against the head scope. Stdout is parsed only after a clean exit and a
// restored head. Caller cancellation returns an error and no result. A failed
// or timed-out comparison returns a full-selection reason instead.
func (r Resolver) runComparison(ctx context.Context, co checkout, spec comparisonSpec) (comparisonResult, error) {
	if err := ctx.Err(); err != nil {
		return comparisonResult{}, err
	}
	limit := spec.OutputLimit
	if limit <= 0 {
		limit = labelOutputLimit
	}
	runContext, cancel := context.WithTimeout(ctx, spec.Timeout)
	defer cancel()
	result := runProcess(runContext, processSpec{
		Binary:     spec.TargetDeterminator,
		Args:       targetDeterminatorArguments(spec),
		Dir:        co.layout.Checkout,
		Env:        spec.Environment.Env,
		MaxStdout:  limit,
		MaxStderr:  comparisonDiagnosticLimit,
		StderrTail: toolDiagnosticTail,
	})
	if err := ctx.Err(); err != nil {
		return comparisonResult{}, err
	}
	if errors.Is(runContext.Err(), context.DeadlineExceeded) {
		return comparisonResult{Reason: ReasonComparisonTimeout, Diagnostic: "target determinator exceeded its deadline"}, nil
	}
	if result.Err != nil || result.ExitCode != 0 || result.PipeWaitExpired {
		return comparisonResult{Reason: ReasonComparisonFailed, Diagnostic: toolFailure(result, "target determinator").Error()}, nil
	}
	// The head check shares the comparison deadline, so a stalled Git command here
	// is a timeout, the same as a stalled Target Determinator run.
	headErr := r.checkHead(runContext, co)
	if err := ctx.Err(); err != nil {
		return comparisonResult{}, err
	}
	if errors.Is(runContext.Err(), context.DeadlineExceeded) {
		return comparisonResult{Reason: ReasonComparisonTimeout, Diagnostic: "target determinator exceeded its deadline"}, nil
	}
	if headErr != nil {
		return comparisonResult{Reason: ReasonComparisonFailed, Diagnostic: sanitizeDiagnostic(headErr.Error())}, nil
	}
	labels, err := parseSelectionLabels(result.Stdout, result.StdoutTruncated, spec.ScopeLabels)
	if err != nil {
		return comparisonResult{Reason: ReasonComparisonOutputInvalid, Diagnostic: sanitizeDiagnostic(err.Error())}, nil
	}
	return comparisonResult{Labels: labels}, nil
}
