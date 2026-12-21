package core

const (
	MemoryCoreBudget         = 2048
	MemorySummaryMaxRunes    = 120
	EmployeeCoreSummaryLimit = 4
	EmployeeCoreTitleLimit   = 8
	EmployeeCoreLimit        = 12
	EmployeeCoreBudget       = 1024
)

type MemorySummaryView struct {
	EffectiveSummary string `json:"effective_summary,omitempty"`
	SummarySource    string `json:"summary_source,omitempty"`
}

// MemoryExposure records representation only, never the contents of a prompt.
type MemoryExposure struct {
	ID             string `json:"id"`
	Revision       int    `json:"revision"`
	Representation string `json:"representation"`
}
type MemoryOverflow struct {
	ID       string `json:"id"`
	Revision int    `json:"revision"`
	Reason   string `json:"reason"`
}
type MemoryBoundaryReceipt struct {
	Round       int              `json:"round"`
	PackedBytes int              `json:"packed_bytes"`
	Core        []MemoryExposure `json:"core"`
	References  []MemoryExposure `json:"references"`
	Overflow    []MemoryOverflow `json:"overflow"`
}
