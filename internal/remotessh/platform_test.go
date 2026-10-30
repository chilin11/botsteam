package remotessh

import "testing"

func TestTargetAvailabilitySeparatesClientFromRemote(t *testing.T) {
	opts := Options{SupportedTargets: map[string]bool{"linux/amd64:posix": true, "linux/arm64:posix": true}}
	for _, clientOS := range []string{"darwin", "linux", "windows"} {
		for _, clientArch := range []string{"amd64", "arm64"} {
			for _, remoteArch := range []string{"amd64", "arm64"} {
				p := Profile{OS: "linux", Arch: remoteArch, Shell: "posix"}
				if !targetAvailable(opts, p, clientOS, clientArch) {
					t.Errorf("Linux VPS blocked for %s/%s -> %s", clientOS, clientArch, TargetKey(p))
				}
			}
		}
	}
	p := Profile{OS: "linux", Arch: "amd64", Shell: "posix"}
	if targetAvailable(Options{}, p, "darwin", "arm64") {
		t.Fatal("empty capability configuration must fail closed")
	}
	for _, client := range [][2]string{{"freebsd", "amd64"}, {"linux", "386"}} {
		if targetAvailable(opts, p, client[0], client[1]) {
			t.Errorf("unsupported client allowed: %v", client)
		}
	}
	for _, p := range []Profile{{OS: "linux", Arch: "386", Shell: "posix"}, {OS: "linux", Arch: "amd64", Shell: "cmd"}, {OS: "darwin", Arch: "amd64", Shell: "posix"}} {
		if targetAvailable(opts, p, "windows", "amd64") {
			t.Errorf("unconfigured capability allowed: %s", TargetKey(p))
		}
	}
	p = Profile{OS: "windows", Arch: "amd64", Shell: "powershell"}
	opts.SupportedTargets[TargetKey(p)] = true
	opts.ValidatedTargets = map[string]string{"windows/amd64->windows/amd64:powershell": "test"}
	if targetAvailable(opts, p, "windows", "amd64") {
		t.Fatal("Windows client support must not silently enable Windows remote execution")
	}
}
