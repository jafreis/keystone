package discovery

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type proofResult struct {
	outcome    ResolutionOutcome
	reason     SelectionReason
	base       string
	candidate  string
	diagnostic string
	incomplete bool
	fatal      bool
}

func defaultHistoryPolicy(policy HistoryPolicy) (HistoryPolicy, error) {
	if policy.MaxRounds == 0 {
		policy.MaxRounds = defaultMaxRounds
	}
	if policy.RecoveryTimeout == 0 {
		policy.RecoveryTimeout = defaultRecoveryLimit
	}
	if policy.MaxOutputBytes == 0 {
		policy.MaxOutputBytes = defaultMaxOutputBytes
	}
	if policy.MaxRounds < 0 || policy.MaxRounds > defaultMaxRounds {
		return HistoryPolicy{}, errors.New("history max rounds must be between 0 and 2")
	}
	if policy.RecoveryTimeout < 0 || policy.RecoveryTimeout > defaultRecoveryLimit {
		return HistoryPolicy{}, errors.New("history recovery timeout must be between 0 and 15 seconds")
	}
	if policy.MaxOutputBytes < 1024 || policy.MaxOutputBytes > defaultMaxOutputBytes {
		return HistoryPolicy{}, errors.New("history output limit must be between 1024 and 65536 bytes")
	}
	if len(policy.Depths) == 0 {
		policy.Depths = []int{32, 128}
		if len(policy.Depths) > policy.MaxRounds {
			policy.Depths = policy.Depths[:policy.MaxRounds]
		}
	}
	if len(policy.Depths) > policy.MaxRounds {
		return HistoryPolicy{}, errors.New("history depths exceed max rounds")
	}
	for _, depth := range policy.Depths {
		if depth <= 0 || depth > 128 {
			return HistoryPolicy{}, errors.New("history depth must be between 1 and 128")
		}
	}
	return policy, nil
}

func validateHistorySource(source HistorySource) error {
	location := source.Location
	if location == "" || strings.HasPrefix(location, "-") || strings.ContainsAny(location, "\x00\r\n\t") {
		return errors.New("history source is invalid")
	}
	parsed, err := url.Parse(location)
	if err != nil || parsed.User != nil {
		return errors.New("history source is invalid")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme == "" {
		return nil
	}
	switch scheme {
	case "file", "git", "ssh", "http", "https":
	default:
		return fmt.Errorf("history source protocol %q is not supported", sanitizeDiagnostic(scheme))
	}
	allowed := false
	for _, protocol := range source.AllowedProtocols {
		if strings.EqualFold(protocol, scheme) {
			allowed = true
			break
		}
	}
	if scheme == "file" && len(source.AllowedProtocols) == 0 {
		allowed = true
	}
	if !allowed {
		return fmt.Errorf("history source protocol %q is not approved", sanitizeDiagnostic(scheme))
	}
	if scheme != "file" && parsed.Host == "" {
		return errors.New("history source host is required")
	}
	return nil
}

func (r Resolver) fetchHistory(ctx context.Context, req Request, source HistorySource, ids []string, depth int) error {
	if err := validateHistorySource(source); err != nil {
		return err
	}
	arguments := []string{
		"fetch",
		"--no-tags",
		"--no-write-fetch-head",
		"--no-recurse-submodules",
		"--depth=" + strconv.Itoa(depth),
		"--",
		source.Location,
	}
	arguments = append(arguments, ids...)
	result := r.gitRunner().Run(ctx, req.GitDir, arguments)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if result.Err != nil || result.ExitCode != 0 || result.OutputTruncated {
		return commandFailure(result, "history fetch")
	}
	return nil
}

func (r Resolver) recoverHistory(
	ctx context.Context,
	req Request,
	policy HistoryPolicy,
	source HistorySource,
	ids []string,
	prove func(context.Context) (proofResult, error),
) (proofResult, FetchMetadata) {
	metadata := FetchMetadata{Termination: FetchNotAttempted}
	if err := ctx.Err(); err != nil {
		metadata.Termination = FetchCanceled
		return proofResult{outcome: OutcomeCanceled, reason: ReasonCanceled, diagnostic: sanitizeDiagnostic(err.Error()), fatal: true}, metadata
	}
	recoveryContext, cancel := context.WithTimeout(ctx, policy.RecoveryTimeout)
	defer cancel()
	for index, depth := range policy.Depths {
		if index >= policy.MaxRounds {
			break
		}
		if err := ctx.Err(); err != nil {
			metadata.Termination = FetchCanceled
			return proofResult{outcome: OutcomeCanceled, reason: ReasonCanceled, diagnostic: sanitizeDiagnostic(err.Error()), fatal: true}, metadata
		}
		if err := recoveryContext.Err(); err != nil {
			metadata.Termination = FetchDeadline
			return proofResult{outcome: OutcomeFullScope, reason: ReasonHistoryBudgetExhausted, diagnostic: "history recovery deadline exceeded"}, metadata
		}
		metadata.Attempts++
		metadata.Depths = append(metadata.Depths, depth)
		if err := r.fetchHistory(recoveryContext, req, source, ids, depth); err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				metadata.Termination = FetchCanceled
				return proofResult{outcome: OutcomeCanceled, reason: ReasonCanceled, diagnostic: sanitizeDiagnostic(err.Error()), fatal: true}, metadata
			}
			if errors.Is(err, context.DeadlineExceeded) || recoveryContext.Err() == context.DeadlineExceeded {
				metadata.Termination = FetchDeadline
				return proofResult{outcome: OutcomeFullScope, reason: ReasonHistoryBudgetExhausted, diagnostic: "history recovery deadline exceeded"}, metadata
			}
			metadata.Termination = FetchUnavailable
			return proofResult{outcome: OutcomeFullScope, reason: ReasonHistoryUnavailable, diagnostic: sanitizeDiagnostic(err.Error())}, metadata
		}

		result, err := prove(recoveryContext)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				metadata.Termination = FetchCanceled
				return proofResult{outcome: OutcomeCanceled, reason: ReasonCanceled, diagnostic: sanitizeDiagnostic(err.Error()), fatal: true}, metadata
			}
			metadata.Termination = FetchUnavailable
			return proofResult{outcome: OutcomeFailed, reason: ReasonGraphError, diagnostic: sanitizeDiagnostic(err.Error()), fatal: true}, metadata
		}
		if !result.incomplete {
			metadata.Termination = FetchCompleted
			return result, metadata
		}
	}
	if err := ctx.Err(); err != nil {
		metadata.Termination = FetchCanceled
		return proofResult{outcome: OutcomeCanceled, reason: ReasonCanceled, diagnostic: sanitizeDiagnostic(err.Error()), fatal: true}, metadata
	}
	metadata.Termination = FetchBudgetExhausted
	return proofResult{outcome: OutcomeFullScope, reason: ReasonHistoryBudgetExhausted, diagnostic: "history recovery budget exhausted"}, metadata
}

func requestRecoverySource(req Request) (HistorySource, bool, error) {
	if req.HistorySource == nil {
		return HistorySource{}, false, nil
	}
	if err := validateHistorySource(*req.HistorySource); err != nil {
		return HistorySource{}, true, err
	}
	return *req.HistorySource, true, nil
}

func deadlineMessage(timeout time.Duration) string {
	return fmt.Sprintf("history recovery deadline exceeded after %s", timeout)
}
