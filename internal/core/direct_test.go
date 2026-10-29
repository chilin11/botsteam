package core

import (
	"regexp"
	"testing"
)

func TestDirectorylessIdentityIsExplicitAndSafe(t *testing.T) {
	id := DirectorylessProjectID("../../Bot /中文")
	if !regexp.MustCompile(`^direct_[0-9a-f]{32}$`).MatchString(id) || id != DirectorylessProjectID("../../Bot /中文") || id == DirectorylessProjectID("another") {
		t.Fatalf("unsafe/unstable identity: %q", id)
	}
	p := &Project{ID: id, Mode: ModeDirect, DefaultEmployeeID: "../../Bot /中文"}
	if !IsDirectorylessProject(p) {
		t.Fatal("explicit chat was not recognized")
	}
	for _, other := range []*Project{nil, {ID: "legacy", Mode: ModeDirect, DefaultEmployeeID: p.DefaultEmployeeID}, {ID: "direct_legacy", Mode: ModeDirect, DefaultEmployeeID: p.DefaultEmployeeID}, {ID: id, RootPath: ".", Mode: ModeDirect, DefaultEmployeeID: p.DefaultEmployeeID}} {
		if IsDirectorylessProject(other) {
			t.Fatalf("legacy/bound project reinterpreted: %+v", other)
		}
	}
}
