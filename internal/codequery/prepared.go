package codequery

import (
	"botsteam/internal/codequerydeps"
	"context"
	"errors"
	"os"
	"path/filepath"
)

// RunPrepared is the production entry point, called only after authorization
// on the execution host. Validate first, then lazily prepare a missing backend.
// Run alone is the offline path used by the protocol tests.
func RunPrepared(ctx context.Context, root string, q Request) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if !filepath.IsAbs(root) {
		return Result{}, errors.New("absolute project root required")
	}
	original, err := os.Lstat(root)
	if err != nil || !original.IsDir() {
		return Result{}, errors.New("project directory no longer available")
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return Result{}, err
	}
	p, err := prepare(real, q)
	if err != nil {
		return Result{}, err
	}
	dirs := searchDirs(real)
	required := []string{p.name}
	switch p.name {
	case "ast-grep-server":
		required = append(required, "ast-grep")
	case "serena":
		required = append(required, "ty")
	case "gopls":
		required = append(required, "go")
	}
	for _, name := range required {
		if _, missing := findExecutable(real, dirs, name); missing != nil {
			home, e := os.UserHomeDir()
			if e != nil {
				return Result{}, e
			}
			home, e = filepath.EvalSymlinks(home)
			if e != nil {
				return Result{}, e
			}
			cache := filepath.Join(home, ".botsteam", "code-tools")
			if within(real, cache) || within(cache, real) {
				return Result{}, errors.New("code tools cache must be outside the project")
			}
			if err := codequerydeps.Ensure(ctx, q.Operation); err != nil {
				return Result{}, err
			}
			// Installation can take minutes and changes trusted executable paths.
			// Revalidate both query paths and descendant PATH at this boundary only.
			p, err = prepare(real, q)
			if err != nil {
				return Result{}, err
			}
			dirs = searchDirs(real)
			break
		}
	}
	now, err := os.Lstat(root)
	if err != nil || !os.SameFile(now, original) {
		return Result{}, errors.New("project directory changed during code tool setup")
	}
	return runPlan(ctx, real, q, p, dirs)
}

// RunPreparedPooled ensures dependencies are present and then runs the query
// via the provided scope-isolated Pool (falling back to one-shot runPlan if nil).
func (pool *Pool) RunPrepared(ctx context.Context, scope PoolScope, root string, q Request) (Result, error) {
	if pool == nil {
		return RunPrepared(ctx, root, q)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if !filepath.IsAbs(root) {
		return Result{}, errors.New("absolute project root required")
	}
	original, err := os.Lstat(root)
	if err != nil || !original.IsDir() {
		return Result{}, errors.New("project directory no longer available")
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return Result{}, err
	}
	p, err := prepare(real, q)
	if err != nil {
		return Result{}, err
	}
	dirs := searchDirs(real)
	required := []string{p.name}
	switch p.name {
	case "ast-grep-server":
		required = append(required, "ast-grep")
	case "serena":
		required = append(required, "ty")
	case "gopls":
		required = append(required, "go")
	}
	for _, name := range required {
		if _, missing := findExecutable(real, dirs, name); missing != nil {
			home, e := os.UserHomeDir()
			if e != nil {
				return Result{}, e
			}
			home, e = filepath.EvalSymlinks(home)
			if e != nil {
				return Result{}, e
			}
			cache := filepath.Join(home, ".botsteam", "code-tools")
			if within(real, cache) || within(cache, real) {
				return Result{}, errors.New("code tools cache must be outside the project")
			}
			if err := codequerydeps.Ensure(ctx, q.Operation); err != nil {
				return Result{}, err
			}
			p, err = prepare(real, q)
			if err != nil {
				return Result{}, err
			}
			dirs = searchDirs(real)
			break
		}
	}
	now, err := os.Lstat(root)
	if err != nil || !os.SameFile(now, original) {
		return Result{}, errors.New("project directory changed during code tool setup")
	}
	return pool.runPlan(ctx, scope, real, q, p, dirs)
}
