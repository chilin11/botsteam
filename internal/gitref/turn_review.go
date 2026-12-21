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
	diff := func(format string) ([]byte, error) {
		return runGit(ctx, dir, nil, maxOutputBytes, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-abbrev", "-z", format, "--relative", before, after, "--", ".")
	}
	raw, err := diff("--numstat")
	if err != nil {
		return nil, err
	}
	names, err := diff("--raw")
	metadata := !errors.Is(err, ErrTooLarge)
	if !metadata {
		// Full OIDs cost more than the legacy status list. Keep the summary
		// available without versions when only the metadata exceeds the cap.
		names, err = diff("--name-status")
	}
	if err != nil {
		return nil, err
	}
	status := strings.Split(string(names), "\x00")
	var out []ReviewChange
	for _, line := range strings.Split(string(raw), "\x00") {
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) != 3 || len(status) < 2 || status[1] != fields[2] {
			return nil, errors.New("inconsistent turn diff")
		}
		c := ReviewChange{ChangeSummary: ChangeSummary{Path: fields[2], Status: "modified"}, Binary: fields[0] == "-"}
		kind := status[0]
		if metadata {
			meta := strings.Fields(strings.TrimPrefix(kind, ":"))
			if len(meta) != 5 || !strings.HasPrefix(kind, ":") {
				return nil, errors.New("invalid turn diff metadata")
			}
			c.Before = ReviewBlob{OID: meta[2], Mode: meta[0], Exists: meta[0] != "000000"}
			c.After = ReviewBlob{OID: meta[3], Mode: meta[1], Exists: meta[1] != "000000"}
			kind = meta[4]
		}
		switch kind {
		case "A":
			c.Status = "added"
		case "D":
			c.Status = "deleted"
		}
		status = status[2:]
		if !c.Binary {
			c.Additions, err = strconv.Atoi(fields[0])
			if err != nil {
				return nil, err
			}
			c.Deletions, err = strconv.Atoi(fields[1])
			if err != nil {
				return nil, err
			}
		}
		out = append(out, c)
	}
	if len(status) != 1 || status[0] != "" {
		return nil, errors.New("inconsistent turn diff")
	}
	return out, nil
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
