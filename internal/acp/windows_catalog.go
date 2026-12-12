package acp

import "debug/pe"

const windowsIsolationPolicy = 1

type windowsIsolationPin struct {
	OS      string `json:"os"`
	Policy  int    `json:"policy"`
	Version string `json:"version"`
	Machine uint16 `json:"pe_machine"`
	SHA512  string `json:"sha512"`
}

// Only reviewed artifacts belong here. Keep previous entries while they remain
// supported; a rolling manifest never grants permission to use isolated logins.
type windowsBuild struct {
	windowsIsolationPin
	ArchiveSHA256 string
}

var windowsBuilds = [...]windowsBuild{
	{windowsIsolationPin{"windows", windowsIsolationPolicy, "1.5.25", pe.IMAGE_FILE_MACHINE_AMD64, "e1fed5a7e87a1235822a3714f898481bffa0597be98fa72bc6b1fce7e31930daf1b0d47c1d6ba949202d8853862551b3c9ab382d7c935a7af0e1d0bbc646f2e5"}, "de7196fff446bd7cc853f14b31f7cb6976fd67efec94a8fc9ee16d92f7581093"},
}

// Ordered oldest first. The preview installer targets the latest x64 entry.
var MinWindowsIsolationVersion = windowsBuilds[0].Version
var windowsCompatibleBuild = windowsBuilds[len(windowsBuilds)-1]
var windowsCompatibleRelease = manifest{
	Version: windowsCompatibleBuild.Version,
	URL:     "https://github.com/google-antigravity/antigravity-cli/releases/download/" + windowsCompatibleBuild.Version + "/agy_cli_windows_x64.zip",
	SHA512:  windowsCompatibleBuild.SHA512,
}

func approvedWindowsBuild(pin windowsIsolationPin) bool {
	for _, build := range windowsBuilds {
		if build.windowsIsolationPin == pin {
			return true
		}
	}
	return false
}

func windowsMachine(arch string) uint16 {
	switch arch {
	case "amd64":
		return pe.IMAGE_FILE_MACHINE_AMD64
	case "arm64":
		return pe.IMAGE_FILE_MACHINE_ARM64
	}
	return 0
}
