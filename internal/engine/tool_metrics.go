package engine

import "encoding/json"

// Project only bounded counts and flags. Never retain command text, fetched
// pages, symbol bodies, verification IDs or private log references here.
func projectToolMetrics(out map[string]any, name, text string, structured map[string]json.RawMessage) {
	if len(text) > 2<<20 || len(text) == 0 {
		return
	}
	switch name {
	case "bash", "task_wait":
		if string(structured["run_log"]) != "true" {
			return
		}
		var r struct {
			Bytes                         int
			Truncated, Complete, Redacted bool
			Output                        *string
		}
		if json.Unmarshal([]byte(text), &r) == nil && r.Truncated && r.Complete && !r.Redacted && r.Output != nil && r.Bytes > len(*r.Output) && r.Bytes <= 16<<20 {
			out["summaryBytesOmitted"] = r.Bytes - len(*r.Output)
		}
	case "read_batch", "web_fetch":
		var batch struct {
			Status string
			Items  []struct {
				Status    string
				Truncated bool
			}
			Truncated bool
		}
		if json.Unmarshal([]byte(text), &batch) != nil || len(batch.Items) > 20 {
			return
		}
		if len(batch.Items) == 0 {
			if name == "web_fetch" && batch.Status == "ok" {
				out["batchItems"] = 1
				if batch.Truncated {
					out["resultIncomplete"] = true
				} else {
					out["batchComplete"] = 1
				}
			}
			return
		}
		ok := 0
		for _, item := range batch.Items {
			if item.Status == "ok" && !item.Truncated {
				ok++
			}
		}
		out["batchItems"], out["batchComplete"] = len(batch.Items), ok
		if batch.Truncated || ok != len(batch.Items) {
			out["resultIncomplete"] = true
		}
	case "code_query", "test_impact", "code_context", "git_inspect":
		var r struct {
			PoolReused            *bool `json:"pool_reused"`
			Incomplete, Truncated bool
			Symbols               []struct {
				Body                 string
				Ambiguous, Truncated bool
			}
		}
		if json.Unmarshal([]byte(text), &r) != nil {
			return
		}
		if name == "code_query" && r.PoolReused != nil {
			out["poolReused"] = *r.PoolReused
		}
		for _, sym := range r.Symbols {
			if sym.Body == "" || sym.Ambiguous || sym.Truncated {
				r.Incomplete = true
			}
		}
		if r.Incomplete || r.Truncated {
			out["resultIncomplete"] = true
		}
	case "task_result":
		var r struct {
			Evidence []struct{ Reusable bool } `json:"verification_evidence"`
		}
		if json.Unmarshal([]byte(text), &r) != nil || len(r.Evidence) > 16 {
			return
		}
		for _, v := range r.Evidence {
			if v.Reusable {
				out["reusableEvidenceShown"] = true
				break
			}
		}
	}
}
