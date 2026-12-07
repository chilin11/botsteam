package permissions

// UsesProjectPolicyStore is a startup/readiness guard for operations that must
// revoke policy in the same SQLite transaction as a binding mutation. The
// expected store passed by the host is a comparable pointer (the *store.Store).
func (b *Broker) UsesProjectPolicyStore(expected ProjectPolicyStore) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return expected != nil && b.policyStore == expected
}

// InvalidateProjectBinding drops transient authority after Relink's transaction
// commits, while runtime and publication admission are still fenced. Persistent
// policies are read from SQLite, never restored from this cache. Do not invoke
// this in a DB transaction or use it in place of stopping/waiting on live work.
func (b *Broker) InvalidateProjectBinding(projectIDs ...string) {
	b.mu.Lock()
	projects := make(map[string]bool, len(projectIDs))
	for _, id := range projectIDs {
		if id != "" {
			projects[id] = true
			delete(b.policies, id)
			delete(b.gates, id)
		}
	}
	runs := map[string]bool{}
	for token, run := range b.runs {
		if projects[run.ProjectID] {
			runs[run.RunID] = true
			delete(b.runs, token)
			delete(b.desktopGrants, run.RunID)
		}
	}
	for key := range b.oneShots {
		if runs[key.runID] {
			delete(b.oneShots, key)
		}
	}
	for id, l := range b.leases {
		if runs[l.runID] {
			<-l.gate
			delete(b.leases, id)
		}
	}
	for path, c := range b.claims {
		if runs[c.runID] {
			delete(b.claims, path)
		}
	}
	var cancelled []Request
	for _, e := range b.requests {
		if projects[e.request.ProjectID] && e.request.Status == "pending" {
			e.request.Status = "cancelled"
			e.decision <- false
			cancelled = append(cancelled, e.request)
		}
	}
	b.mu.Unlock()
	for _, r := range cancelled {
		b.record(r)
	}
}
