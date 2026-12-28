package gitref

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

// ReviewTrees never substitutes the live workspace for a missing end snapshot.
func ReviewTrees(ctx context.Context, dir, id string) (before, after string, err error) {
	before, after, _, err = ResolveSourceRefs(ctx, dir, "turn", id, "")
	if err != nil || after == "" {
		return "", "", ErrBadRef
	}
	return before, after, nil
}

// ReadReviewBlob distinguishes a missing path from a damaged/expired tree and
// never reads a symlink target or a submodule as historical source text.
func ReadReviewBlob(ctx context.Context, dir, tree, path string, limit int64) ([]byte, bool, error) {
	if !safeCommit.MatchString(tree) {
		return nil, false, ErrBadRef
	}
	raw, err := runGit(ctx, dir, nil, 4096, "--literal-pathspecs", "ls-tree", "-lz", tree, "--", path)
	if err != nil || len(raw) == 0 {
		return nil, false, err
	}
	header, name, ok := strings.Cut(string(raw), "\t")
	fields := strings.Fields(header)
	if !ok || name != path+"\x00" || len(fields) != 4 || (fields[0] != "100644" && fields[0] != "100755") || fields[1] != "blob" || !safeCommit.MatchString(fields[2]) {
		return nil, false, errors.New("not a regular snapshot file")
	}
	size, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil {
		return nil, false, err
	}
	if size > limit {
		return nil, true, ErrTooLarge
	}
	data, err := runGit(ctx, dir, nil, limit, "cat-file", "blob", fields[2])
	return data, true, err
}

type ReviewBlob struct {
	OID, Mode string
	Exists    bool
}

type ReviewChange struct {
	ChangeSummary
	Binary        bool
	Before, After ReviewBlob `json:"-"`
}

func ReviewChanges(ctx context.Context, dir, before, after string) ([]ReviewChange, error) {
	// Use NUL framing even for Unicode and whitespace; renames are two paths so
	// that each file can be looked up independently on both sides.
	if !safeCommit.MatchString(before) || !safeCommit.MatchString(after) {
		return nil, ErrBadRef
	}
	return diffChanges(ctx, dir, "diff", "--relative", before, after, "--", ".")
}

// ReviewBlobSizes verifies object availability in one batch without reading file contents.
func ReviewBlobSizes(ctx context.Context, dir string, changes []ReviewChange) map[string]int64 {
	var input strings.Builder
	sizes := make(map[string]int64)
	for _, c := range changes {
		for _, b := range []ReviewBlob{c.Before, c.After} {
			if _, seen := sizes[b.OID]; seen || !b.Exists || (b.Mode != "100644" && b.Mode != "100755") || len(b.OID) != 40 || !safeCommit.MatchString(b.OID) {
				continue
			}
			sizes[b.OID] = -1
			input.WriteString(b.OID + "\n")
		}
	}
	if input.Len() == 0 {
		return nil
	}
	raw, err := runGitInput(ctx, dir, nil, strings.NewReader(input.String()), maxOutputBytes, "cat-file", "--batch-check")
	if err != nil {
		return nil
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[1] == "blob" {
			if size, err := strconv.ParseInt(fields[2], 10, 64); err == nil {
				sizes[fields[0]] = size
			}
		}
	}
	return sizes
}
