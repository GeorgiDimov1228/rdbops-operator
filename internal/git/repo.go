// Package git wraps go-git for the operator's clone/fetch/commit/push needs.
//
// One Repo instance owns one local working tree on disk; the operator
// re-uses the same path between reconciles to avoid full reclones.
package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"
)

// Repo is a thin wrapper around a single local clone.
type Repo struct {
	URL       string
	Branch    string
	LocalPath string
	Auth      transport.AuthMethod
}

// HeadCommit returns the SHA of the current HEAD.
func (r *Repo) HeadCommit() (string, error) {
	gr, err := gogit.PlainOpen(r.LocalPath)
	if err != nil {
		return "", err
	}
	ref, err := gr.Head()
	if err != nil {
		return "", err
	}
	return ref.Hash().String(), nil
}

// Sync ensures r.LocalPath is a fresh checkout of r.URL @ r.Branch.
//
// First call: clones into r.LocalPath.
// Subsequent calls: fetches origin and hard-resets to origin/<branch>.
//
// Hard reset is intentional: the local working tree is disposable. All
// authoritative state lives on the remote and in K8s etcd; the operator never
// makes uncommitted local edits that need preserving.
func (r *Repo) Sync(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(r.LocalPath, ".git")); errors.Is(err, os.ErrNotExist) {
		return r.clone(ctx)
	} else if err != nil {
		return err
	}
	return r.fetchAndReset(ctx)
}

func (r *Repo) clone(ctx context.Context) error {
	if err := os.MkdirAll(r.LocalPath, 0o755); err != nil {
		return err
	}
	_, err := gogit.PlainCloneContext(ctx, r.LocalPath, false, &gogit.CloneOptions{
		URL:           r.URL,
		Auth:          r.Auth,
		ReferenceName: plumbing.NewBranchReferenceName(r.Branch),
		SingleBranch:  true,
		Depth:         1,
		Progress:      nil,
	})
	if err != nil {
		return fmt.Errorf("clone %s: %w", r.URL, err)
	}
	return nil
}

func (r *Repo) fetchAndReset(ctx context.Context) error {
	gr, err := gogit.PlainOpen(r.LocalPath)
	if err != nil {
		return err
	}
	err = gr.FetchContext(ctx, &gogit.FetchOptions{
		Auth:     r.Auth,
		RefSpecs: []config.RefSpec{config.RefSpec(fmt.Sprintf("+refs/heads/%s:refs/remotes/origin/%s", r.Branch, r.Branch))},
		Force:    true,
	})
	if err != nil && !errors.Is(err, gogit.NoErrAlreadyUpToDate) {
		return fmt.Errorf("fetch: %w", err)
	}

	remoteRef, err := gr.Reference(plumbing.NewRemoteReferenceName("origin", r.Branch), true)
	if err != nil {
		return fmt.Errorf("resolve origin/%s: %w", r.Branch, err)
	}
	wt, err := gr.Worktree()
	if err != nil {
		return err
	}
	return wt.Reset(&gogit.ResetOptions{
		Mode:   gogit.HardReset,
		Commit: remoteRef.Hash(),
	})
}

// CommitAndPush stages the given relative paths, commits with the supplied
// message and author, then pushes to origin/<branch>.
//
// Returns the new commit SHA on success. On non-fast-forward rejection the
// caller should re-run Sync and retry.
func (r *Repo) CommitAndPush(ctx context.Context, message string, author Author, addPaths []string) (string, error) {
	gr, err := gogit.PlainOpen(r.LocalPath)
	if err != nil {
		return "", err
	}
	wt, err := gr.Worktree()
	if err != nil {
		return "", err
	}
	for _, p := range addPaths {
		if _, err := wt.Add(p); err != nil {
			return "", fmt.Errorf("git add %s: %w", p, err)
		}
	}
	hash, err := wt.Commit(message, &gogit.CommitOptions{
		Author: &object.Signature{
			Name:  author.Name,
			Email: author.Email,
			When:  time.Now(),
		},
	})
	if err != nil {
		return "", fmt.Errorf("git commit: %w", err)
	}
	err = gr.PushContext(ctx, &gogit.PushOptions{
		Auth:     r.Auth,
		RefSpecs: []config.RefSpec{config.RefSpec(fmt.Sprintf("refs/heads/%s:refs/heads/%s", r.Branch, r.Branch))},
	})
	if err != nil && !errors.Is(err, gogit.NoErrAlreadyUpToDate) {
		return "", fmt.Errorf("git push: %w", err)
	}
	return hash.String(), nil
}

// Author identifies the commit author the operator uses for writeback.
type Author struct {
	Name  string
	Email string
}

// IsNonFastForward reports whether err looks like a remote rejection due to
// a non-fast-forward push, in which case the caller should sync+retry.
func IsNonFastForward(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	for _, marker := range []string{"non-fast-forward", "fetch first", "rejected"} {
		if contains(msg, marker) {
			return true
		}
	}
	return false
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (haystack == needle || indexOf(haystack, needle) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
