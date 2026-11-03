package process

// GroupUsage is a point-in-time reading of one supervised process group.
// CPUSeconds is cumulative; callers derive a rate from two readings.
type GroupUsage struct {
	RSSBytes   int64
	CPUSeconds float64
	Processes  int
}
