package discovery

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type proofResult struct {
	outcome          ResolutionOutcome
	reason           SelectionReason
	base             string
	candidate        string
	candidateRelease string
	diagnostic       string
	incomplete       bool
	fatal            bool
	headVerified     bool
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
	if policy.MaxScratchBytes == 0 {
		policy.MaxScratchBytes = 64 * 1024 * 1024
	}
	if policy.MaxRounds < 0 || policy.MaxRounds > defaultMaxRounds {
		return HistoryPolicy{}, errors.New("history max rounds must be between 0 and 2")
	}
	if policy.RecoveryTimeout < 0 || policy.RecoveryTimeout > defaultRecoveryLimit {
		return HistoryPolicy{}, errors.New("history recovery timeout must be between 0 and 15 seconds")
	}
	if policy.MaxOutputBytes < 1 || policy.MaxOutputBytes > defaultMaxOutputBytes {
		return HistoryPolicy{}, errors.New("history output limit must be between 1 and 65536 bytes")
	}
	if policy.MaxScratchBytes < 1 || policy.MaxScratchBytes > 256*1024*1024 {
		return HistoryPolicy{}, errors.New("history scratch limit must be between 1 and 268435456 bytes")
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
	scheme := strings.ToLower("file")
	if parsed, err := url.Parse(source.Location); err == nil && parsed.Scheme != "" {
		scheme = strings.ToLower(parsed.Scheme)
	}
	arguments := []string{
		"-c",
		"protocol.allow=never",
		"-c",
		"protocol." + scheme + ".allow=always",
		"-c",
		"credential.helper=",
		"fetch",
		"--no-tags",
		"--no-write-fetch-head",
		"--no-recurse-submodules",
		"--depth=" + strconv.Itoa(depth),
		"--",
		source.Location,
	}
	arguments = append(arguments, ids...)
	fetchContext, cancel := context.WithCancel(ctx)
	watchErrors := make(chan error, 1)
	watchDone := make(chan struct{})
	go watchScratchStorage(fetchContext, req.GitDir, req.Policy.MaxScratchBytes, cancel, watchErrors, watchDone)
	result := r.gitRunner().Run(fetchContext, req.GitDir, arguments)
	cancel()
	<-watchDone
	select {
	case watchErr := <-watchErrors:
		return watchErr
	default:
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if result.Err != nil || result.ExitCode != 0 || result.OutputTruncated {
		return commandFailure(result, "history fetch")
	}
	if _, err := boundedDirectorySize(req.GitDir, req.Policy.MaxScratchBytes); err != nil {
		return err
	}
	return nil
}

func (r Resolver) recoverHistory(
	ctx context.Context,
	req Request,
	policy HistoryPolicy,
	source HistorySource,
	ids []string,
	format objectFormat,
	prove func(context.Context, Request) (proofResult, error),
) (proofResult, FetchMetadata) {
	metadata := FetchMetadata{Termination: FetchNotAttempted}
	if err := ctx.Err(); err != nil {
		metadata.Termination = FetchCanceled
		return proofResult{outcome: OutcomeCanceled, reason: ReasonCanceled, diagnostic: sanitizeDiagnostic(err.Error()), fatal: true}, metadata
	}
	recoveryRequest, cleanup, err := r.prepareRecoveryStorage(ctx, req, policy, format)
	if err != nil {
		metadata.Termination = FetchUnavailable
		return proofResult{outcome: OutcomeFullScope, reason: ReasonHistoryUnavailable, diagnostic: sanitizeDiagnostic(err.Error())}, metadata
	}
	defer cleanup()
	r = r.withTempDir(filepath.Dir(recoveryRequest.GitDir))
	recoveryRequest.Policy = policy
	recoveryContext, cancel := context.WithTimeout(ctx, policy.RecoveryTimeout)
	defer cancel()
	lastProof := proofResult{}
	recoveryHeadVerified := func() bool {
		if lastProof.headVerified || ctx.Err() != nil || len(ids) == 0 {
			return lastProof.headVerified
		}
		present, verifyErr := r.verifyCommit(ctx, recoveryRequest.GitDir, ids[0])
		return verifyErr == nil && present
	}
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
			return proofResult{outcome: OutcomeFullScope, reason: ReasonHistoryBudgetExhausted, diagnostic: "history recovery deadline exceeded", headVerified: recoveryHeadVerified()}, metadata
		}
		metadata.Attempts++
		metadata.Depths = append(metadata.Depths, depth)
		if err := r.fetchHistory(recoveryContext, recoveryRequest, source, ids, depth); err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				metadata.Termination = FetchCanceled
				return proofResult{outcome: OutcomeCanceled, reason: ReasonCanceled, diagnostic: sanitizeDiagnostic(err.Error()), fatal: true}, metadata
			}
			if errors.Is(err, context.DeadlineExceeded) || recoveryContext.Err() == context.DeadlineExceeded {
				metadata.Termination = FetchDeadline
				return proofResult{outcome: OutcomeFullScope, reason: ReasonHistoryBudgetExhausted, diagnostic: "history recovery deadline exceeded", headVerified: recoveryHeadVerified()}, metadata
			}
			metadata.Termination = FetchUnavailable
			return proofResult{outcome: OutcomeFullScope, reason: ReasonHistoryUnavailable, diagnostic: sanitizeDiagnostic(err.Error()), headVerified: recoveryHeadVerified()}, metadata
		}

		result, err := prove(recoveryContext, recoveryRequest)
		lastProof = result
		if ctx.Err() != nil {
			metadata.Termination = FetchCanceled
			return proofResult{outcome: OutcomeCanceled, reason: ReasonCanceled, diagnostic: sanitizeDiagnostic(ctx.Err().Error()), fatal: true}, metadata
		}
		if recoveryContext.Err() == context.DeadlineExceeded {
			metadata.Termination = FetchDeadline
			return proofResult{outcome: OutcomeFullScope, reason: ReasonHistoryBudgetExhausted, diagnostic: "history recovery deadline exceeded", headVerified: recoveryHeadVerified()}, metadata
		}
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				metadata.Termination = FetchCanceled
				return proofResult{outcome: OutcomeCanceled, reason: ReasonCanceled, diagnostic: sanitizeDiagnostic(err.Error()), fatal: true}, metadata
			}
			if errors.Is(err, context.DeadlineExceeded) {
				metadata.Termination = FetchDeadline
				return proofResult{outcome: OutcomeFullScope, reason: ReasonHistoryBudgetExhausted, diagnostic: "history recovery deadline exceeded", headVerified: recoveryHeadVerified()}, metadata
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
	return proofResult{outcome: OutcomeFullScope, reason: ReasonHistoryBudgetExhausted, diagnostic: "history recovery budget exhausted", headVerified: recoveryHeadVerified()}, metadata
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

func (r Resolver) prepareRecoveryStorage(ctx context.Context, req Request, policy HistoryPolicy, format objectFormat) (Request, func(), error) {
	objectPath, err := r.gitPath(ctx, req.GitDir, "objects")
	if err != nil {
		return Request{}, func() {}, err
	}
	objectPath, err = filepath.Abs(objectPath)
	if err != nil {
		return Request{}, func() {}, err
	}
	scratchRoot := policy.ScratchRoot
	if scratchRoot == "" {
		scratchRoot = os.TempDir()
	}
	scratchRoot, err = filepath.Abs(scratchRoot)
	if err != nil {
		return Request{}, func() {}, err
	}
	scratch, err := os.MkdirTemp(scratchRoot, "keystone-discovery-")
	if err != nil {
		return Request{}, func() {}, fmt.Errorf("recovery scratch storage is unavailable: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(scratch) }
	if err := os.MkdirAll(filepath.Join(scratch, "objects", "info"), 0o700); err != nil {
		cleanup()
		return Request{}, func() {}, err
	}
	for _, directory := range []string{"objects/pack", "refs/heads", "refs/tags", "info", "hooks"} {
		if err := os.MkdirAll(filepath.Join(scratch, directory), 0o700); err != nil {
			cleanup()
			return Request{}, func() {}, err
		}
	}
	config := "[core]\n\trepositoryformatversion = 0\n\tbare = true\n"
	if format.name == "sha256" {
		config = "[core]\n\trepositoryformatversion = 1\n\tbare = true\n[extensions]\n\tobjectFormat = sha256\n"
	}
	if err := os.WriteFile(filepath.Join(scratch, "config"), []byte(config), 0o600); err != nil {
		cleanup()
		return Request{}, func() {}, err
	}
	if err := os.WriteFile(filepath.Join(scratch, "HEAD"), []byte("ref: refs/heads/keystone-resolver\n"), 0o600); err != nil {
		cleanup()
		return Request{}, func() {}, err
	}
	if err := os.WriteFile(filepath.Join(scratch, "objects", "info", "alternates"), []byte(objectPath+"\n"), 0o600); err != nil {
		cleanup()
		return Request{}, func() {}, err
	}
	if err := r.copyShallowMetadata(ctx, req.GitDir, scratch); err != nil {
		cleanup()
		return Request{}, func() {}, err
	}
	recoveryRequest := req
	recoveryRequest.GitDir = scratch
	return recoveryRequest, cleanup, nil
}

// copyShallowMetadata copies the source's shallow boundary list into destGitDir.
// Alternates share objects but not boundaries. A repository that borrows objects
// must keep its own list, or fetch negotiation assumes the boundary's parents are
// present and the server sends nothing for them.
func (r Resolver) copyShallowMetadata(ctx context.Context, sourceGitDir, destGitDir string) error {
	shallowPath, err := r.gitPath(ctx, sourceGitDir, "shallow")
	if err != nil {
		return err
	}
	info, statErr := os.Stat(shallowPath)
	if os.IsNotExist(statErr) {
		return nil
	}
	if statErr != nil {
		return statErr
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return errors.New("shallow-history metadata is invalid")
	}
	data, err := os.ReadFile(shallowPath)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(destGitDir, "shallow"), data, 0o600)
}

func (r Resolver) gitPath(ctx context.Context, gitDir, name string) (string, error) {
	result := r.gitRunner().Run(ctx, gitDir, []string{"rev-parse", "--git-path", name})
	if result.Err != nil || result.OutputTruncated {
		return "", commandFailure(result, "Git path lookup")
	}
	value, err := singleLine(result.Stdout)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(value) {
		return value, nil
	}
	return filepath.Join(gitDir, value), nil
}

func (r Resolver) withTempDir(tempDir string) Resolver {
	switch runner := r.Runner.(type) {
	case ExecGitRunner:
		r.Runner = ExecGitRunner{GitBinary: runner.GitBinary, MaxOutputBytes: runner.MaxOutputBytes, TempDir: tempDir}
	case *ExecGitRunner:
		copyRunner := *runner
		copyRunner.TempDir = tempDir
		r.Runner = copyRunner
	}
	return r
}

func boundedDirectorySize(root string, limit int64) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		total += info.Size()
		if total > limit {
			return fmt.Errorf("recovery scratch storage exceeds %d bytes", limit)
		}
		return nil
	})
	return total, err
}

func watchScratchStorage(ctx context.Context, root string, limit int64, cancel context.CancelFunc, errors chan<- error, done chan<- struct{}) {
	defer close(done)
	check := func() bool {
		if _, err := boundedDirectorySize(root, limit); err != nil {
			errors <- err
			cancel()
			return true
		}
		return false
	}
	if check() {
		return
	}
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if check() {
				return
			}
		}
	}
}
