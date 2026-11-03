//go:build linux || darwin

package process

import (
	"context"
	"os/exec"
	"testing"
)

func TestParseCPUTime(t *testing.T) {
	for in, want := range map[string]float64{"0:00.05": 0.05, "12:34.50": 754.5, "01:02:03": 3723, "2-00:00:01": 172801} {
		if got, ok := parseCPUTime(in); !ok || got != want {
			t.Errorf("%s: %v %v", in, got, ok)
		}
	}
	if _, ok := parseCPUTime("x:1"); ok {
		t.Fatal("accepted malformed time")
	}
}

func TestParsePSFiltersAndSums(t *testing.T) {
	got := parsePS([]byte(" 10  100 0:01.00\n 10 50 0:00.50\n 11 999 0:09.00\nbad line\n"), map[int]bool{10: true})
	if len(got) != 1 || got[10] != (GroupUsage{RSSBytes: 150 * 1024, CPUSeconds: 1.5, Processes: 2}) {
		t.Fatalf("%+v", got)
	}
}

func TestSampleGroupsReadsSupervisedGroup(t *testing.T) {
	s, err := Start(exec.Command("sleep", "5"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop(context.Background())
	usage, err := SampleGroups(context.Background(), []int{s.GroupID()})
	if err != nil {
		t.Fatal(err)
	}
	if u := usage[s.GroupID()]; u.Processes != 1 || u.RSSBytes <= 0 {
		t.Fatalf("%+v", usage)
	}
}
