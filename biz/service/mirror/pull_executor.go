package mirror

import (
	"context"
	"fmt"
	"strings"

	"github.com/yi-nology/git-manage-service/biz/model/po"
	"github.com/yi-nology/go-git-platform/filter/branchfilter"
	"github.com/yi-nology/go-git-platform/gitbackend"
)

type PullExecutor struct {
	backend gitbackend.GitBackend
}

func NewPullExecutor(backend gitbackend.GitBackend) *PullExecutor {
	return &PullExecutor{backend: backend}
}

type PullResult struct {
	BranchesSynced int
	CommitsPulled  int
	Log            string
}

func (e *PullExecutor) Execute(ctx context.Context, mirror *po.Mirror, logf func(string, ...interface{})) (*PullResult, error) {
	result := &PullResult{}

	repoPath := mirror.Repo.Path
	remoteName := mirror.RemoteName
	if remoteName == "" {
		remoteName = "origin"
	}

	filter, err := branchfilter.New(mirror.BranchFilter)
	if err != nil {
		return nil, fmt.Errorf("invalid branch filter %q: %w", mirror.BranchFilter, err)
	}

	logf("Starting pull mirror for repo %s from %s", mirror.Repo.Name, mirror.RemoteURL)

	fetchOpts := gitbackend.FetchOptions{
		RepoPath: repoPath,
		Remote:   remoteName,
		Tags:     mirror.GitTags,
		Prune:    mirror.GitPrune,
		Auth:     resolveAuth(mirror),
	}

	if !filter.IsEmpty() {
		allBranches, err := e.backend.ListRemoteBranches(ctx, repoPath, remoteName)
		if err != nil {
			return nil, fmt.Errorf("list remote branches: %w", err)
		}
		filtered := filter.FilterBranches(allBranches)
		fetchOpts.Branches = filtered
		logf("Branch filter: %s → matched %d/%d branches", mirror.BranchFilter, len(filtered), len(allBranches))
	}

	fetchResult, err := e.backend.Fetch(ctx, fetchOpts)
	if err != nil {
		return nil, fmt.Errorf("fetch: %w", err)
	}

	if fetchResult != nil {
		result.BranchesSynced = len(fetchResult.FetchedRefs)
		result.CommitsPulled = len(fetchResult.FetchedRefs)
	}

	logf("Pull completed: %d branches synced", result.BranchesSynced)
	return result, nil
}

func PreviewPull(ctx context.Context, backend gitbackend.GitBackend, mirror *po.Mirror) (string, error) {
	remoteName := mirror.RemoteName
	if remoteName == "" {
		remoteName = "origin"
	}

	var preview strings.Builder
	preview.WriteString(fmt.Sprintf("Pull mirror: %s → local (%s)\n", mirror.RemoteURL, mirror.Repo.Name))
	preview.WriteString(fmt.Sprintf("Remote: %s\n", remoteName))
	preview.WriteString(fmt.Sprintf("Tags: %v\n", mirror.GitTags))
	preview.WriteString(fmt.Sprintf("Prune: %v\n", mirror.GitPrune))

	if mirror.BranchFilter != "" {
		filter, err := branchfilter.New(mirror.BranchFilter)
		if err != nil {
			preview.WriteString(fmt.Sprintf("Branch filter: %s (invalid: %v)\n", mirror.BranchFilter, err))
			return preview.String(), nil
		}
		branches, err := backend.ListRemoteBranches(ctx, mirror.Repo.Path, remoteName)
		if err != nil {
			return preview.String(), nil
		}
		filtered := filter.FilterBranches(branches)
		preview.WriteString(fmt.Sprintf("Branch filter: %s\n", mirror.BranchFilter))
		preview.WriteString(fmt.Sprintf("Matched branches (%d/%d):\n", len(filtered), len(branches)))
		for _, b := range filtered {
			preview.WriteString(fmt.Sprintf("  - %s\n", b))
		}
	} else {
		preview.WriteString("Branch filter: none (all branches)\n")
	}

	return preview.String(), nil
}
