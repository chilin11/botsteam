//go:build !linux && !darwin

package process

import "context"

// GroupID is 0 where process-group sampling is unsupported; callers skip it.
func (s *Supervisor) GroupID() int { return 0 }

// SampleGroups reports nothing on platforms without a ps-based sampler.
func SampleGroups(ctx context.Context, groups []int) (map[int]GroupUsage, error) {
	return map[int]GroupUsage{}, nil
}
