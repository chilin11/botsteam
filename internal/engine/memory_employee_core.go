package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// Keep opaque references on a separate allowlist, including budget downgrades.
type employeeReference struct {
	ID             string `json:"id"`
	Revision       int    `json:"revision"`
	Representation string `json:"representation"`
	ReadRequired   bool   `json:"read_required,omitempty"`
}
type employeePromptRow struct {
	employeeReference
	Title   string `json:"title,omitempty"`
	Summary string `json:"summary,omitempty"`
	Trust   string `json:"trust,omitempty"`
	Stale   bool   `json:"stale,omitempty"`
}
type employeePromptRows []employeePromptRow

func (r employeePromptRow) MarshalJSON() ([]byte, error) {
	if r.Representation == refOnly {
		return json.Marshal(r.employeeReference)
	}
	type wire employeePromptRow
	return json.Marshal(wire(r))
}
func (rows employeePromptRows) packedBytes() int {
	if len(rows) == 0 {
		return 0
	}
	b, _ := json.Marshal(rows)
	return len(b)
}

// A policy can change between the SQL snapshot and prompt assembly. Retry
// once, then keep local rows only. The startup path also observes this fence.
func (e *Engine) employeeSnapshot(ctx context.Context, t *core.Task) (store.EmployeeCoreSnapshot, error) {
	var snap store.EmployeeCoreSnapshot
	for range 2 {
		var err error
		snap, err = e.store.EmployeeCoreForTask(ctx, t.ProjectID, t.AssignedEmployeeID, t.ID)
		if err != nil {
			return store.EmployeeCoreSnapshot{}, err
		}
		policy, err := e.store.ProjectMemoryPolicy(ctx, t.ProjectID)
		if err == nil && policy == snap.Policy && policy.ProjectID == t.ProjectID {
			return snap, nil
		}
	}
	snap.Policy = store.MemoryPolicy{ProjectID: t.ProjectID, CrossProject: store.MemoryOff}
	snap.Items = slices.DeleteFunc(snap.Items, func(r store.EmployeeCoreRow) bool { return r.CrossProject })
	return snap, nil
}

// Engine-side ceiling is the intersection of SQL projection and current policy.
func employeeCeiling(t *core.Task, p store.MemoryPolicy, m store.EmployeeCoreRow) string {
	if m.EmployeeID != t.AssignedEmployeeID || m.EmployeeID == "" || m.ID == "" || m.Revision <= 0 || m.PinTier != core.MemoryPinSummary && m.PinTier != core.MemoryPinTitle {
		return ""
	}
	if m.CrossProject {
		if p.ProjectID != t.ProjectID {
			return ""
		}
		switch p.CrossProject {
		case store.MemoryRefOnly:
			return refOnly
		case store.MemorySummary:
		default:
			return ""
		}
	}
	if m.Representation == refOnly {
		return refOnly
	}
	if m.Verification != core.VerificationValidated && m.Verification != core.VerificationRecorded {
		return ""
	}
	if m.Representation != string(m.PinTier) {
		return ""
	}
	return m.Representation
}

func employeeAudience(t *core.Task, p store.MemoryPolicy) string {
	raw, _ := json.Marshal([]any{store.EmployeeCoreVersion, t.ProjectID, t.AssignedEmployeeID, p.CrossProject, p.Revision})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

// Marker metadata is private to the cache. Unlike the public audit it keeps
// the slot and allowed ceiling for deciding per-row reuse after a local edit.
type employeeProvided struct {
	store.EmployeeExposure
	Ceiling string `json:"ceiling"`
}

func reusableEmployee(cp memoryCheckpoint, m store.EmployeeCoreRow) (employeeProvided, bool) {
	if cp.Pins[m.ID] != m.Revision {
		return employeeProvided{}, false
	}
	for _, prior := range cp.EmployeeCoreProvided {
		if prior.ID != m.ID || prior.Revision != m.Revision || prior.PinTier != m.PinTier || prior.Ceiling != m.Representation {
			continue
		}
		if prior.Representation == refOnly || prior.Representation == m.Representation || !m.CrossProject && prior.Representation == "title" && m.Representation == "summary" {
			return prior, true
		}
	}
	return employeeProvided{}, false
}

func attachEmployeeCore(t *core.Task, cp memoryCheckpoint, packet *memoryBoundary, snap store.EmployeeCoreSnapshot, fresh func(core.MemoryEntry) *memoryFreshness) {
	next := &packet.next
	next.EmployeeCoreVersion = store.EmployeeCoreVersion
	next.EmployeeAudience = employeeAudience(t, snap.Policy)
	next.EmployeeCoreProvided, next.EmployeeCorePending = nil, nil
	reuse := cp.Initialized && !cp.Refresh && !packet.Recheck && cp.EmployeeCoreVersion == store.EmployeeCoreVersion && cp.EmployeeAudience == next.EmployeeAudience && cp.EmployeeCore != ""
	packet.employeePolicy = snap.Policy
	packet.employeeSkip = map[string]bool{}
	receipt := &packet.employeeReceipt
	*receipt = store.EmployeeBoundaryReceipt{EmployeeCoreVersion: store.EmployeeCoreVersion, EmployeeBudgetBytes: core.EmployeeCoreBudget, EmployeeMaxItems: core.EmployeeCoreLimit, EmployeePolicyRevision: snap.Policy.Revision, EmployeeCore: []store.EmployeeExposure{}, EmployeeOverflow: []store.EmployeeExposure{}}
	h := sha256.New()
	enc := json.NewEncoder(h)
	_ = enc.Encode(next.EmployeeAudience)
	remaining := core.EmployeeCoreLimit
	slots := map[core.MemoryPinTier]int{core.MemoryPinSummary: core.EmployeeCoreSummaryLimit, core.MemoryPinTitle: core.EmployeeCoreTitleLimit}
	var selected []store.EmployeeCoreRow
	for _, m := range snap.Items {
		m.Representation = employeeCeiling(t, snap.Policy, m)
		if m.Representation == "" || packet.employeeSkip[m.ID] {
			continue
		}
		packet.employeeSkip[m.ID] = true
		_ = enc.Encode([]any{m.ID, m.Revision, m.PinTier, m.Representation})
		reason := ""
		if slots[m.PinTier] <= 0 || remaining == 0 {
			reason = "slot_limit"
		} else {
			remaining--
			slots[m.PinTier]--
			if reuse {
				if prior, ok := reusableEmployee(cp, m); ok {
					next.EmployeeCoreProvided = append(next.EmployeeCoreProvided, prior)
					continue
				}
			}
			trial := append(packet.EmployeeCore, employeePromptRow{employeeReference: employeeReference{m.ID, m.Revision, refOnly, true}})
			if len(m.ID) <= 128 && trial.packedBytes() <= core.EmployeeCoreBudget {
				packet.EmployeeCore = trial
				selected = append(selected, m)
				continue
			}
			reason = "byte_budget"
			next.EmployeeCorePending = append(next.EmployeeCorePending, memoryReference{m.ID, m.Revision})
		}
		overflow := store.EmployeeExposure{ID: m.ID, Revision: m.Revision, Reason: reason, PinTier: m.PinTier}
		if m.CrossProject && m.Representation == refOnly {
			overflow.PinTier = core.MemoryPinNone
		}
		receipt.EmployeeOverflow = append(receipt.EmployeeOverflow, overflow)
	}
	next.EmployeeCore = hex.EncodeToString(h.Sum(nil)[:16])
	// All selected rows already have a reserved minimal reference. A larger
	// representation is admitted only if the whole escaped array still fits.
	for i, m := range selected {
		if m.Representation != refOnly {
			packet.EmployeeCore.upgrade(i, m, fresh(m.FreshnessInput) != nil)
		}
		actual := packet.EmployeeCore[i].Representation
		audit := store.EmployeeExposure{ID: m.ID, Revision: m.Revision, PinTier: m.PinTier, Representation: actual}
		switch {
		case m.CrossProject && m.Representation == refOnly:
			audit.Reason = "policy_ref_only"
		case actual != m.Representation:
			audit.Reason = "byte_budget"
		case m.CrossProject:
			audit.Reason = "policy_summary"
		}
		next.EmployeeCoreProvided = append(next.EmployeeCoreProvided, employeeProvided{audit, m.Representation})
		if m.CrossProject && actual == refOnly {
			audit.PinTier = core.MemoryPinNone
		}
		receipt.EmployeeCore = append(receipt.EmployeeCore, audit)
		addMemoryPin(next, m.ID, m.Revision)
	}
	receipt.EmployeePackedBytes = packet.EmployeeCore.packedBytes()
}

func (rows employeePromptRows) upgrade(i int, m store.EmployeeCoreRow, stale bool) {
	minimal := rows[i]
	row := employeePromptRow{employeeReference: employeeReference{m.ID, m.Revision, m.Representation, m.Representation == "title"}, Trust: "confirmed", Stale: stale}
	if m.Verification == core.VerificationRecorded {
		row.Trust = "bot_recorded_unverified"
	}
	if !m.CrossProject || m.Representation == "title" {
		row.Title = m.Title
	}
	if m.Representation == "summary" && m.EffectiveSummary != "" {
		row.Summary = m.EffectiveSummary
		rows[i] = row
		if rows.packedBytes() <= core.EmployeeCoreBudget {
			return
		}
	}
	if row.Title != "" {
		row.Representation, row.ReadRequired, row.Summary = "title", true, ""
		rows[i] = row
		if rows.packedBytes() <= core.EmployeeCoreBudget {
			return
		}
	}
	rows[i] = minimal
}
