import AppKit
import Foundation

let id = "com.chi.botsteam"
let target = "/Applications/BotsTeam.app"
let mode = CommandLine.arguments.last
func fail(_ text: String) -> Never {
    FileHandle.standardError.write(Data((text + "\n").utf8))
    exit(1)
}
let apps = NSRunningApplication.runningApplications(withBundleIdentifier: id)
if mode == "stopped" {
    if !apps.isEmpty { fail("Quit BotsTeam with Command-Q before installing.") }
    exit(0)
}
let ls = NSWorkspace.shared.urlForApplication(withBundleIdentifier: id)?.path
guard ls == target else { fail("Unexpected LaunchServices default: \(ls ?? "none")") }
guard let prefs = UserDefaults.standard.persistentDomain(forName: "com.apple.dock"),
      let tiles = prefs["persistent-apps"] as? [[String: Any]] else { fail("Cannot inspect Dock preferences") }
var pins = 0
for tile in tiles {
    guard let data = tile["tile-data"] as? [String: Any] else { continue }
    let raw = (data["file-data"] as? [String: Any])?["_CFURLString"] as? String
    let path = raw.flatMap { URL(string: $0)?.path }
    guard data["bundle-identifier"] as? String == id || data["file-label"] as? String == "BotsTeam" || path == target else { continue }
    pins += 1
    guard pins == 1, path == target else { fail("Duplicate or misdirected Dock pin: \(path ?? "unknown")") }
    if let book = data["book"] as? Data {
        var stale = false
        let resolved = try URL(resolvingBookmarkData: book, options: [.withoutUI, .withoutMounting], relativeTo: nil, bookmarkDataIsStale: &stale)
        guard resolved.path == target, !stale else { fail("Stale or wrong Dock bookmark: \(resolved.path); re-pin the installed app.") }
    }
}
if mode == "running" {
    guard apps.count == 1, let app = apps.first, app.bundleURL?.path == target,
          app.executableURL?.path == target + "/Contents/MacOS/BotsTeam" else { fail("Expected one running installed BotsTeam") }
    print(app.processIdentifier)
}
print("LaunchServices: \(target); Dock: \(pins == 1 ? target : "not pinned")")
