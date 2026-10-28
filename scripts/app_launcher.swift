import Cocoa
import WebKit

class AppDelegate: NSObject, NSApplicationDelegate, NSWindowDelegate, WKUIDelegate, WKScriptMessageHandlerWithReply {
    var window: NSWindow!
    var webView: WKWebView!
    var backendProcess: Process?
    let targetURL = URL(string: "http://127.0.0.1:8099")!
    var folderPanel: NSOpenPanel?

    func applicationDidFinishLaunching(_ notification: Notification) {
        setupWindow()
        if startBackendServer() { loadWhenReady() } else { NSApp.terminate(nil) }
    }

    @discardableResult
    func startBackendServer() -> Bool {
        do {
            let fm = FileManager.default
            let bundle = Bundle.main
            guard let executable = bundle.executableURL,
                  let resources = bundle.resourceURL else {
                throw NSError(domain: "BotsTeam", code: 1, userInfo: [NSLocalizedDescriptionKey: "Invalid application bundle"])
            }
            let legacy = bundle.bundleURL.deletingLastPathComponent()
            let defaults = UserDefaults.standard
            let dataHome: URL
            if let override = ProcessInfo.processInfo.environment["BOTSTEAM_DATA_HOME"] {
                dataHome = URL(fileURLWithPath: override, isDirectory: true)
            } else if let saved = defaults.string(forKey: "dataHome") {
                dataHome = URL(fileURLWithPath: saved, isDirectory: true)
            } else if fm.fileExists(atPath: legacy.appendingPathComponent("botsteam.db").path) {
                // Preserve the existing database and private data in place; no unsafe live-file copying.
                dataHome = legacy
                defaults.set(dataHome.path, forKey: "dataHome")
            } else {
                dataHome = try fm.url(for: .applicationSupportDirectory, in: .userDomainMask,
                                      appropriateFor: nil, create: true).appendingPathComponent("BotsTeam", isDirectory: true)
                defaults.set(dataHome.path, forKey: "dataHome")
            }
            try fm.createDirectory(at: dataHome, withIntermediateDirectories: true)
            let workspace = dataHome == legacy ? legacy : dataHome.appendingPathComponent("Workspace", isDirectory: true)
            try fm.createDirectory(at: workspace, withIntermediateDirectories: true)
            let proc = Process()
            proc.executableURL = executable.deletingLastPathComponent().appendingPathComponent("BotsTeam-backend")
            proc.currentDirectoryURL = dataHome
            proc.arguments = ["-addr=127.0.0.1:8099", "-open=false",
                              "-db=" + dataHome.appendingPathComponent("botsteam.db").path,
                              "-data-dir=" + dataHome.appendingPathComponent(".botsteam").path,
                              "-workspace=" + workspace.path,
                              "-pi=" + resources.appendingPathComponent("pi-engine/pi").path]
            proc.terminationHandler = { process in
                if process.terminationStatus != 0 {
                    DispatchQueue.main.async { self.showStartupError("Backend exited (status \(process.terminationStatus)). Check port 8099 and the data directory. No existing data was replaced.") }
                }
            }
            try proc.run()
            backendProcess = proc
            return true
        } catch {
            showStartupError(error.localizedDescription)
            return false
        }
    }

    func showStartupError(_ message: String) {
        let alert = NSAlert()
        alert.messageText = "BotsTeam could not start"
        alert.informativeText = message
        alert.alertStyle = .critical
        alert.runModal()
    }

    func setupWindow() {
        let rect = NSRect(x: 0, y: 0, width: 1200, height: 820)
        let styleMask: NSWindow.StyleMask = [
            .titled, .closable, .miniaturizable, .resizable, .fullSizeContentView
        ]

        window = NSWindow(contentRect: rect, styleMask: styleMask, backing: .buffered, defer: false)
        window.center()
        window.title = "BotsTeam"
        window.titlebarAppearsTransparent = true
        window.titleVisibility = .hidden
        window.backgroundColor = NSColor.black
        window.isMovableByWindowBackground = true
        window.minSize = NSSize(width: 860, height: 580)
        window.delegate = self

        let config = WKWebViewConfiguration()
        if ProcessInfo.processInfo.environment["BOTSTEAM_DATA_HOME"] != nil {
            config.websiteDataStore = .nonPersistent()
        }
        config.preferences.setValue(true, forKey: "developerExtrasEnabled")
        config.userContentController.addScriptMessageHandler(self, contentWorld: .page, name: "chooseProjectDirectory")

        webView = WKWebView(frame: rect, configuration: config)
        webView.uiDelegate = self
        webView.autoresizingMask = [.width, .height]
        webView.setValue(false, forKey: "drawsBackground")

        window.contentView?.addSubview(webView)
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    // Only the local app's main frame can request a user-driven folder sheet.
    func userContentController(_ userContentController: WKUserContentController,
                               didReceive message: WKScriptMessage,
                               replyHandler: @escaping (Any?, String?) -> Void) {
        let origin = message.frameInfo.securityOrigin
        guard message.name == "chooseProjectDirectory", message.frameInfo.isMainFrame,
              message.webView === webView, origin.protocol == targetURL.scheme,
              origin.host == targetURL.host, origin.port == targetURL.port else {
            replyHandler(nil, "Folder selection is only available in the local app")
            return
        }
        guard folderPanel == nil else {
            replyHandler(nil, "A folder selection is already open")
            return
        }
        let english = (message.body as? [String: Any])?["language"] as? String == "en"
        let panel = NSOpenPanel()
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.allowsMultipleSelection = false
        panel.canCreateDirectories = true
        panel.resolvesAliases = true
        panel.title = english ? "Open project folder" : "打开项目文件夹"
        panel.message = english ? "Choose a local folder, or create a new folder here. Files stay on your Mac." : "选择本地文件夹，也可以在此新建文件夹。文件始终保留在你的 Mac 上。"
        panel.prompt = english ? "Open project" : "打开项目"
        folderPanel = panel
        panel.beginSheetModal(for: window) { [weak self] response in
            self?.folderPanel = nil
            guard response == .OK, let url = panel.url else {
                replyHandler(["cancelled": true], nil)
                return
            }
            let folder = url.resolvingSymlinksInPath().standardizedFileURL
            replyHandler(["path": folder.path], nil)
        }
    }

    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping () -> Void) {
        let alert = NSAlert(); alert.messageText = message; alert.runModal(); completionHandler()
    }

    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (Bool) -> Void) {
        let alert = NSAlert(); alert.messageText = message
        alert.addButton(withTitle: "OK"); alert.addButton(withTitle: "Cancel")
        completionHandler(alert.runModal() == .alertFirstButtonReturn)
    }

    func webView(_ webView: WKWebView, runJavaScriptTextInputPanelWithPrompt prompt: String, defaultText: String?, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (String?) -> Void) {
        let alert = NSAlert(); alert.messageText = prompt
        let input = NSTextField(frame: NSRect(x: 0, y: 0, width: 320, height: 24)); input.stringValue = defaultText ?? ""
        alert.accessoryView = input; alert.addButton(withTitle: "OK"); alert.addButton(withTitle: "Cancel")
        completionHandler(alert.runModal() == .alertFirstButtonReturn ? input.stringValue : nil)
    }

    func loadWhenReady() {
        var attempts = 0
        func check() {
            var req = URLRequest(url: targetURL)
            req.timeoutInterval = 0.5
            let task = URLSession.shared.dataTask(with: req) { [weak self] _, response, _ in
                if let http = response as? HTTPURLResponse, http.statusCode >= 200 && http.statusCode < 500 {
                    DispatchQueue.main.async {
                        self?.webView.load(URLRequest(url: self!.targetURL))
                    }
                } else {
                    attempts += 1
                    if attempts < 60 {
                        DispatchQueue.main.asyncAfter(deadline: .now() + 0.1) {
                            check()
                        }
                    } else {
                        DispatchQueue.main.async {
                            self?.webView.load(URLRequest(url: self!.targetURL))
                        }
                    }
                }
            }
            task.resume()
        }
        check()
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        return true
    }

    func applicationWillTerminate(_ notification: Notification) {
        backendProcess?.terminate()
    }
}

let app = NSApplication.shared
let delegate = AppDelegate()
app.delegate = delegate
app.setActivationPolicy(.regular)
app.run()
