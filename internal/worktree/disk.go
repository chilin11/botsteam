package worktree

import (
	"botsteam/internal/gitref"
	"bytes"
	"context"
	"math"
	"strconv"
	"strings"
)

const DiskReserveBytes int64 = 512 << 20
const checkoutNumerator, checkoutDenominator = 6, 5

type DiskWarning struct {
	Code           string `json:"code"`
	AvailableBytes int64  `json:"available_bytes"`
	RequiredBytes  int64  `json:"required_bytes"`
	EstimatedBytes int64  `json:"estimated_bytes"`
	CanOverride    bool   `json:"can_override"`
	Volume         string `json:"volume"`
}

func (d *DiskWarning) Error() string { return d.Code }

func (m *Manager) checkDisk(target, common string, estimate, includes int64) *DiskWarning {
	required := (estimate*checkoutNumerator+checkoutDenominator-1)/checkoutDenominator + includes + DiskReserveBytes
	for i, dir := range []string{target, common} {
		available, err := m.available(dir)
		volume := "checkout"
		if i == 1 {
			volume = "objects"
			required = DiskReserveBytes
			estimate = 0
		}
		code := "insufficient_disk_space"
		if err != nil {
			code = "disk_space_unknown"
		} else if available >= required {
			continue
		}
		return &DiskWarning{Code: code, AvailableBytes: available, RequiredBytes: required, EstimatedBytes: estimate, CanOverride: true, Volume: volume}
	}
	return nil
}

func estimateCheckout(ctx context.Context, repo, commit string) (int64, error) {
	raw, err := runGit(ctx, repo, "ls-tree", "-rlz", commit)
	if err != nil {
		return 0, err
	}
	var total int64
	var paths bytes.Buffer
	count := 0
	for len(raw) > 0 {
		item, next, ok := bytes.Cut(raw, []byte{0})
		if !ok {
			return 0, ErrState
		}
		raw = next
		header, path, ok := bytes.Cut(item, []byte{'\t'})
		fields := bytes.Fields(header)
		if !ok || len(fields) != 4 || string(fields[1]) != "blob" {
			return 0, ErrState
		}
		n, err := strconv.ParseInt(string(fields[3]), 10, 64)
		if err != nil || n < 0 || n > math.MaxInt64/8-total {
			return 0, ErrState
		}
		total += n
		paths.Write(path)
		paths.WriteByte(0)
		count++
	}
	if count == 0 {
		return 0, nil
	}
	attrs := []string{"filter", "working-tree-encoding", "ident", "eol", "text"}
	out, err := gitref.ManagedGit(ctx, repo, &paths, 32<<20, append([]string{"check-attr", "--cached", "-z", "--stdin"}, attrs...)...)
	if err != nil {
		return 0, err
	}
	for range count * len(attrs) {
		for range 2 {
			_, out, _ = bytes.Cut(out, []byte{0})
		}
		value, rest, ok := bytes.Cut(out, []byte{0})
		if !ok || !strings.EqualFold(string(value), "unspecified") && string(value) != "unset" {
			return 0, ErrUnsafe
		}
		out = rest
	}
	if len(out) != 0 {
		return 0, ErrState
	}
	return total, nil
}
