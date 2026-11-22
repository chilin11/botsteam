package remotessh

import "testing"

func TestParseUnameMapsHelperPlatforms(t *testing.T) {
	for _, c := range []struct{ in, os, arch string }{
		{"Linux\nx86_64\n", "linux", "amd64"},
		{"Linux\naarch64\n", "linux", "arm64"},
		{"Darwin\narm64\n", "darwin", "arm64"},
		{"FreeBSD\namd64\n", "", "amd64"},
		{"Linux\narmv7l\n", "linux", ""},
	} {
		goos, goarch, _, ok := parseUname(c.in)
		if !ok || goos != c.os || goarch != c.arch {
			t.Fatalf("%q => %q %q %v", c.in, goos, goarch, ok)
		}
	}
	// Shell start-up noise is not a platform answer; the probe then stays silent.
	for _, noise := range []string{"welcome to the box\nLinux\nx86_64\n", "Access denied\n"} {
		if _, _, _, ok := parseUname(noise); ok {
			t.Fatalf("%q must not be trusted as a platform answer", noise)
		}
	}
}
