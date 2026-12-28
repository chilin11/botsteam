package readbatch

import (
	"encoding/json"
	"strings"
)

func encoded(v any) int { b, _ := json.Marshal(v); return len(b) }

// Recount updates the exact compact JSON size after optional cache projections.
// If it returns ErrBudget, use the original Execute response instead.
func (r *Response) Recount(budget int) error {
	if budget == 0 {
		budget = DefaultBudget
	}
	r.Truncated = false
	for _, item := range r.Items {
		r.Truncated = r.Truncated || item.Truncated
	}
	for {
		n := encoded(r)
		if n == r.Bytes {
			break
		}
		r.Bytes = n
	}
	if r.Bytes > budget {
		return ErrBudget
	}
	return nil
}

func fit(resp Response, budget int) (Response, error) {
	if budget == 0 {
		budget = DefaultBudget
	}
	pending := make([][]TextRange, len(resp.Items))
	next := make([]*Range, len(resp.Items))
	for i, item := range resp.Items {
		if len(item.Ranges) == 0 {
			continue
		}
		pending[i], next[i] = item.Ranges, item.NextRange
		first := item.Ranges[0]
		item.Ranges = []TextRange{}
		item.Truncated = true
		item.NextRange = &Range{first.Start, first.End}
		resp.Items[i] = item
	}
	// Reserve every status and continuation before spending space on text.
	resp.Bytes = budget
	left := budget - encoded(resp)
	if left < 0 {
		return Response{}, ErrBudget
	}
	for i, rs := range pending {
		if len(rs) == 0 {
			continue
		}
		item := &resp.Items[i]
		limit := left + encoded(item)
		for j, r := range rs {
			item.Ranges = append(item.Ranges, r)
			item.NextRange = next[i]
			if j+1 < len(rs) {
				following := rs[j+1]
				item.NextRange = &Range{following.Start, following.End}
			}
			item.Truncated = item.NextRange != nil
			if len(r.Text) <= limit && encoded(item) <= limit {
				continue
			}
			// Keep only whole lines: a partial line must never become a cache receipt.
			item.Truncated = true
			item.NextRange = &Range{r.Start, r.End}
			item.Ranges = item.Ranges[:j]
			sample := r.Text[:min(len(r.Text), limit)]
			lo, hi := 0, min(strings.Count(sample, "\n"), r.End-r.Start)
			for lo < hi {
				mid := (lo + hi + 1) / 2
				candidate := *item
				candidate.Ranges = append(item.Ranges, TextRange{r.Start, r.Start + mid - 1, take(sample, mid)})
				candidate.NextRange = &Range{r.Start + mid, r.End}
				if encoded(candidate) <= limit {
					lo = mid
				} else {
					hi = mid - 1
				}
			}
			if lo > 0 {
				item.Ranges = append(item.Ranges, TextRange{r.Start, r.Start + lo - 1, take(sample, lo)})
				item.NextRange[0] += lo
			}
			break
		}
		left = limit - encoded(item)
	}
	if err := resp.Recount(budget); err != nil {
		return Response{}, err
	}
	return resp, nil
}
