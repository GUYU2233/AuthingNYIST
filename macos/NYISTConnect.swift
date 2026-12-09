import AppKit
import SwiftUI
import Combine
import Darwin
import ServiceManagement

// The CLI is the sole config writer and networking implementation. Neither argv nor logs carry secrets.
private enum CoreFailure: Error {
    case failed
    case explained(String)

    // Map only known core errors. Never display raw stderr, URLs or credentials.
    static func from(_ data: Data) -> CoreFailure {
        let text = String(data: data, encoding: .utf8) ?? ""
        let messages = [
            ("cannot verify current Wi-Fi", "macOS 无法读取 Wi-Fi 名称。请手动加入校园网，选择对应网络并勾选手动连接模式。"),
            ("campus Wi-Fi is not a saved", "请先在系统 Wi-Fi 设置中加入所选校园网。"),
            ("portal unavailable", "无法访问校园网认证服务器。请确认已连接校园网，并检查代理或 VPN。"),
            ("authentication rejected", "认证被拒绝，请检查账号和密码。"),
            ("another account is online", "当前已有其他账号在线，请先通过校园网门户处理该连接。"),
            ("username and password are required", "请先填写用户名和密码。")
        ]
        for (key, message) in messages where text.contains(key) { return .explained(message) }
        return .failed
    }
}

final class ConnectionModel: ObservableObject {
    @Published var network = "nyist-tec"
    @Published var username = ""
    @Published var password = ""
    @Published var manualNetwork = false
    @Published var background = true
    @Published var startMinimized = false
    @Published var busy = true
    @Published var loaded = false
    @Published var keepingAlive = false
    @Published var message = "正在读取配置…"
    @Published var online: Bool? = nil
    @Published var updateResult: String? = nil
    var onConnected: ((String, Bool) -> Void)?
    static let releaseURL = URL(string: "https://github.com/GUYU2233/AuthingNYIST/releases")!

    var statusText: String {
        if busy { return "处理中" }
        if !loaded { return "配置不可用" }
        if keepingAlive { return online == false ? "保活中 · 离线" : "保活中" }
        guard let online = online else { return "状态未知" }
        return online ? "在线" : "离线"
    }
    private let worker = DispatchQueue(label: "AuthingNYIST.core")
    private var document: [String: Any] = [:] // Preserve settings not exposed by this GUI.
    private var daemon: Process? // Access only on worker.
    private var quitting = false
    let configURL: URL
    private let executable: URL

    init() {
        configURL = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
            .appendingPathComponent("AuthingNYIST/config.json")
        executable = Bundle.main.bundleURL.appendingPathComponent("Contents/MacOS/nyist-core")
    }

    // Runs only on the worker. stdout (including --config-json's password) stays in memory.
    private func invoke(_ flag: String, input: Data? = nil) throws -> Data {
        let process = Process()
        process.executableURL = executable
        process.arguments = ["--config", configURL.path, flag]
        let output = Pipe()
        process.standardOutput = output
        let errors = Pipe()
        process.standardError = errors
        let pipe = Pipe()
        if input == nil { process.standardInput = FileHandle.nullDevice }
        else { process.standardInput = pipe }
        try process.run()
        defer {
            try? pipe.fileHandleForWriting.close()
            // Also reap on stdin write/read errors so a failed operation cannot leave a child behind.
            if process.isRunning { kill(process.processIdentifier, SIGKILL) }
            process.waitUntilExit()
        }
        // Never block the UI; bound a stuck CLI, and escalate if SIGTERM is ignored.
        let timeout = DispatchWorkItem { if process.isRunning { process.terminate() } }
        let killTimeout = DispatchWorkItem { if process.isRunning { kill(process.processIdentifier, SIGKILL) } }
        DispatchQueue.global().asyncAfter(deadline: .now() + 45, execute: timeout)
        DispatchQueue.global().asyncAfter(deadline: .now() + 48, execute: killTimeout)
        defer { timeout.cancel(); killTimeout.cancel() }
        if let data = input {
            // Config is small; the core reads all stdin before returning a result.
            try pipe.fileHandleForWriting.write(contentsOf: data)
            try pipe.fileHandleForWriting.close()
        }
        let data = output.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        let errorData = errors.fileHandleForReading.readDataToEndOfFile()
        guard process.terminationStatus == 0 else { throw CoreFailure.from(errorData) }
        guard data.count <= 1024 * 1024 else { throw CoreFailure.failed }
        return data
    }

    func load(completion: @escaping () -> Void) {
        worker.async {
            do {
                let data = try self.invoke("--config-json")
                guard let config = try JSONSerialization.jsonObject(with: data) as? [String: Any],
                      let network = config["network"] as? String,
                      ["auto", "nyist-tec", "nyist-stu"].contains(network),
                      let username = config["username"] as? String,
                      let password = config["password"] as? String else { throw CoreFailure.failed }
                DispatchQueue.main.async {
                    self.document = config
                    self.network = network; self.username = username; self.password = password
                    self.manualNetwork = config["manualNetwork"] as? Bool ?? false
                    self.background = true
                    self.startMinimized = config["startMinimized"] as? Bool ?? false
                    self.loaded = true; self.busy = false
                    self.message = "配置已读取。"
                    completion()
                    self.perform("status")
                }
            } catch {
                DispatchQueue.main.async {
                    self.busy = false
                    self.message = "无法读取配置。为保护已有数据，保存与连接已禁用。请检查配置后重新打开应用。"
                    completion()
                }
            }
        }
    }

    private func snapshot() throws -> Data {
        var next = document
        next["network"] = network; next["username"] = username; next["password"] = password
        next["manualNetwork"] = manualNetwork
        next["background"] = background; next["startMinimized"] = startMinimized
        return try JSONSerialization.data(withJSONObject: next)
    }

    private func startDaemon(network: String, manual: Bool) throws {
        guard daemon == nil else { return }
        let process = Process()
        process.executableURL = executable
        process.arguments = ["--config", configURL.path, "--daemon-json"]
        process.standardInput = FileHandle.nullDevice
        let events = Pipe()
        process.standardOutput = events
        process.standardError = FileHandle.nullDevice
        process.terminationHandler = { [weak self] ended in
            guard let owner = self else { return }
            owner.worker.async {
                guard owner.daemon === ended else { return }
                owner.daemon = nil
                DispatchQueue.main.async {
                    owner.keepingAlive = false
                    owner.online = nil
                    if !owner.quitting { owner.message = "保活进程已停止。请查询状态；需要时重新连接。" }
                }
            }
        }
        try process.run()
        daemon = process
        DispatchQueue.global(qos: .utility).async {
            var buffer = Data()
            var wasOnline = true // Initial --connect already confirmed and notified.
            while true {
                let data = events.fileHandleForReading.availableData
                if data.isEmpty { break }
                buffer.append(data)
                guard buffer.count <= 65536 else { break }
                while let end = buffer.firstIndex(of: 10) {
                    let line = buffer[..<end]
                    buffer.removeSubrange(...end)
                    guard let event = try? JSONSerialization.jsonObject(with: Data(line)) as? [String: Any],
                          let online = event["Online"] as? Bool else { continue }
                    let recovered = online && !wasOnline
                    wasOnline = online
                    let observed = event["Network"] as? String ?? ""
                    let currentNetwork = ["nyist-tec", "nyist-stu"].contains(observed) ? observed : network
                    self.worker.async {
                        guard self.daemon === process else { return }
                        DispatchQueue.main.async {
                            self.online = online
                            if !online { self.message = "校园网暂时离线，正在自动重连…" }
                            else if recovered {
                                self.message = "校园网连接已恢复。"
                                self.onConnected?(currentNetwork, manual)
                            }
                        }
                    }
                }
            }
        }
    }

    private func stopDaemon() {
        guard let process = daemon else { return }
        daemon = nil // Suppress expected termination notifications.
        if process.isRunning {
            process.terminate()
            let force = DispatchWorkItem { if process.isRunning { kill(process.processIdentifier, SIGKILL) } }
            DispatchQueue.global().asyncAfter(deadline: .now() + 5, execute: force)
            process.waitUntilExit()
            force.cancel()
        }
    }

    // Mutating operations remain serialized; the core permits read-only status outside its daemon lock.
    func perform(_ action: String) {
        guard !busy, !quitting, loaded || action == "update" else { return }
        if action == "connect" && (username.isEmpty || password.isEmpty) {
            message = "请先填写用户名和密码。"; return
        }
        if action == "connect" && manualNetwork && network == "auto" {
            message = "手动连接模式请选择 nyist-tec 或 nyist-stu。"; return
        }
        guard !keepingAlive || ["stop", "disconnect", "status", "update"].contains(action) else { return }
        let input: Data
        do { input = try snapshot() } catch { message = "无法处理配置。"; return }
        let selectedNetwork = network
        let selectedManual = manualNetwork
        busy = true
        message = "正在处理…"
        worker.async {
            var result = "操作已完成。"
            var alive = self.daemon != nil
            var inspectedOnline: Bool? = nil
            var updateText: String? = nil
            do {
                switch action {
                case "save":
                    _ = try self.invoke("--save-config-stdin", input: input)
                    result = "配置已保存（本地明文，权限 0600）。"
                case "connect":
                    _ = try self.invoke("--save-config-stdin", input: input)
                    _ = try self.invoke("--connect")
                    try self.startDaemon(network: selectedNetwork, manual: selectedManual)
                    alive = true
                    inspectedOnline = true
                    result = "连接成功，保活运行中。"
                case "disconnect":
                    self.stopDaemon()
                    alive = false
                    _ = try self.invoke("--disconnect")
                    inspectedOnline = false
                    result = "已请求注销校园网；保活已停止。"
                case "stop":
                    self.stopDaemon()
                    alive = false
                    result = "保活已停止，校园网连接保留。"
                case "status":
                    let data = try self.invoke("--status-json")
                    guard let status = try JSONSerialization.jsonObject(with: data) as? [String: Any],
                          let online = status["Online"] as? Bool else { throw CoreFailure.failed }
                    // Do not surface untrusted server messages or credentials.
                    if let diagnostic = status["Message"] as? String, !online,
                       !["Disconnected", ""].contains(diagnostic) {
                        switch diagnostic {
                        case "No network connection": result = "未检测到网络连接，请先加入校园网。"
                        case "Not on selected campus Wi-Fi": result = "当前 Wi-Fi 与所选校园网不一致。"
                        default: result = "无法确认校园网状态。请检查系统 Wi-Fi；若无法读取网络名称，可使用手动连接模式。"
                        }
                    } else {
                        inspectedOnline = online
                        result = online ? "已保存账号：校园网在线。" : "已保存账号：校园网离线。"
                    }
                case "update":
                    let data = try self.invoke("--check-update")
                    guard let text = String(data: data, encoding: .utf8), !text.isEmpty else { throw CoreFailure.failed }
                    // Display plain text only; release navigation always uses our fixed URL.
                    updateText = String(text.prefix(4096))
                    result = "更新检查完成。"
                default: throw CoreFailure.failed
                }
            } catch {
                if case CoreFailure.explained(let explanation) = error { result = explanation }
                else { result = "操作失败。请检查配置、校园网络和核心程序后重试。" }
                alive = self.daemon != nil
                if action == "update" { updateText = "检查更新失败，请检查网络后重试。" }
            }
            DispatchQueue.main.async {
                self.keepingAlive = alive; self.busy = false; self.message = result
                if let online = inspectedOnline { self.online = online }
                else if ["status", "connect", "disconnect"].contains(action) { self.online = nil }
                if let text = updateText { self.updateResult = text }
                if action == "connect" && inspectedOnline == true { self.onConnected?(selectedNetwork, selectedManual) }
            }
        }
    }

    func shutdown(completion: @escaping () -> Void) {
        quitting = true; busy = true
        worker.async {
            self.stopDaemon() // Stopping a foreground daemon does not log out.
            DispatchQueue.main.async { completion() }
        }
    }
}

private struct TerminalSignature: View {
    @State private var cursorVisible = false
    var body: some View {
        HStack(spacing: 0) {
            Text("[CIPS@NYIST ~]$")
            Text("_")
                .opacity(cursorVisible ? 1 : 0)
                .accessibilityHidden(true)
        }
        .font(.system(size: 14, weight: .medium, design: .monospaced))
        .foregroundColor(Color(red: 0.38, green: 0.93, blue: 0.62))
        .padding(.horizontal, 14).padding(.vertical, 12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color(red: 0.07, green: 0.09, blue: 0.10))
        .clipShape(RoundedRectangle(cornerRadius: 8))
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("[CIPS@NYIST ~]$")
        .onAppear {
            withAnimation(.easeInOut(duration: 0.55).repeatForever(autoreverses: true)) {
                cursorVisible = true
            }
        }
        .onDisappear { cursorVisible = false }
    }
}

struct ContentView: View {
    @ObservedObject var model: ConnectionModel
    @State private var confirmDisconnect = false
    @StateObject private var loginItem = LoginItemModel()
    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack(spacing: 14) {
                if let logo = NSImage(named: "NYISTConnect") {
                    Image(nsImage: logo).resizable().interpolation(.high)
                        .scaledToFit().frame(width: 64, height: 64)
                        .accessibilityLabel("NYIST Connect 标志")
                }
                VStack(alignment: .leading, spacing: 4) {
                    Text("NYIST Connect").font(.largeTitle).bold()
                    Text("南阳理工学院 · 校园网连接").foregroundColor(.secondary)
                }
            }
            Group {
                Picker("网络", selection: $model.network) {
                    Text("自动识别").tag("auto")
                    Text("nyist-tec").tag("nyist-tec")
                    Text("nyist-stu").tag("nyist-stu")
                }.pickerStyle(SegmentedPickerStyle())
                Text("如 macOS 无法读取 Wi-Fi 名称，请先在系统中加入校园网，选择对应网络并勾选手动连接。")
                    .font(.footnote).foregroundColor(.secondary)
                TextField("用户名", text: $model.username)
                SecureField("密码", text: $model.password)
                Toggle("已手动连接校园网（不自动切换 Wi-Fi）", isOn: $model.manualNetwork)
                    .disabled(model.network == "auto")
                Toggle("启动时收起窗口", isOn: $model.startMinimized)
            }.disabled(model.busy || !model.loaded || model.keepingAlive)
            VStack(alignment: .leading, spacing: 4) {
                Toggle("登录时自动启动", isOn: Binding(
                    get: { loginItem.requested },
                    set: { loginItem.setEnabled($0) }
                )).disabled(loginItem.changing)
                Text(loginItem.feedback ?? loginItem.statusText)
                    .font(.footnote).foregroundColor(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }
            HStack {
                Button("保存") { model.perform("save") }.disabled(model.keepingAlive)
                Button("连接并保活") { model.perform("connect") }.disabled(model.keepingAlive)
                Button("查询状态") { model.perform("status") }
                Button("断开…") { confirmDisconnect = true }
            }.disabled(model.busy || !model.loaded)
            Button("停止保活") { model.perform("stop") }
                .disabled(model.busy || !model.keepingAlive)
            Text(model.message).fixedSize(horizontal: false, vertical: true).frame(minHeight: 40, alignment: .topLeading)
            Divider()
            HStack {
                Button("检查更新") { model.perform("update") }.disabled(model.busy)
                Button("发行页面") { NSWorkspace.shared.open(ConnectionModel.releaseURL) }
                Button("管理登录项…") {
                    SMAppService.openSystemSettingsLoginItems()
                }
            }
            Text("关闭窗口后常驻菜单栏并从 Dock 隐藏，可从菜单栏重新打开。选择“退出”才停止保活。密码以本地明文保存（权限 0600）。修改配置前请先停止保活。")
                .font(.footnote).foregroundColor(.secondary).fixedSize(horizontal: false, vertical: true)
            TerminalSignature()
        }
        .padding(24).frame(width: 520)
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.didBecomeActiveNotification)) { _ in
            loginItem.refresh()
        }
        .alert(isPresented: $confirmDisconnect) {
            Alert(title: Text("确认断开校园网？"), message: Text("将先停止保活，再向认证服务器请求注销，网络连接可能中断。"),
                  primaryButton: .destructive(Text("断开")) { model.perform("disconnect") }, secondaryButton: .cancel(Text("取消")))
        }
    }
}

final class AppDelegate: NSObject, NSApplicationDelegate, NSWindowDelegate, NSMenuDelegate {
    private let model = ConnectionModel()
    private lazy var notifications = ConnectionNotifier(service: SystemConnectionNotifications())
    private var window: NSWindow!
    private var item: NSStatusItem!
    private var lockFD: Int32 = -1
    private var terminating = false
    private var subscriptions = Set<AnyCancellable>()
    private var actionItems: [String: NSMenuItem] = [:]

    func applicationDidFinishLaunching(_ notification: Notification) {
        if let logo = NSImage(named: "NYISTConnect") { NSApp.applicationIconImage = logo }
        model.onConnected = { [weak self] network, manual in
            self?.notifications.connected(network: network, manual: manual)
        }
        // A second GUI must not create another keepalive against the same configuration.
        let directory = model.configURL.deletingLastPathComponent()
        do { try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700]) }
        catch { NSApp.terminate(nil); return }
        lockFD = open(directory.appendingPathComponent("gui.lock").path, O_CREAT | O_RDWR | O_NOFOLLOW | O_CLOEXEC, 0o600)
        guard lockFD >= 0, flock(lockFD, LOCK_EX | LOCK_NB) == 0 else {
            let alert = NSAlert(); alert.messageText = "应用已运行或无法锁定配置目录。"
            alert.informativeText = "请通过菜单栏打开现有窗口，或检查本地配置目录权限。"
            alert.runModal(); NSApp.terminate(nil); return
        }
        window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 570, height: 520), styleMask: [.titled, .closable, .miniaturizable], backing: .buffered, defer: false)
        window.title = "NYIST Connect"; window.delegate = self; window.isReleasedWhenClosed = false
        let content = NSHostingView(rootView: ContentView(model: model))
        window.contentView = content
        window.setContentSize(content.fittingSize)
        window.center()
        item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        let menu = NSMenu()
        menu.autoenablesItems = false
        menu.delegate = self
        func add(_ title: String, _ key: String = "", id: String? = nil, handler: @escaping () -> Void) {
            let entry = MenuActionItem(title: title, key: key, handler: handler)
            menu.addItem(entry)
            if let id = id { actionItems[id] = entry }
        }
        add("设置…", "o") { [weak self] in self?.showWindow() }
        menu.addItem(NSMenuItem.separator())
        add("连接并保活", id: "connect") { [weak self] in self?.performFromMenu("connect") }
        add("查询状态", id: "status") { [weak self] in self?.performFromMenu("status") }
        add("断开校园网…", id: "disconnect") { [weak self] in self?.disconnect() }
        add("停止保活", id: "stop") { [weak self] in self?.performFromMenu("stop") }
        menu.addItem(NSMenuItem.separator())
        add("检查更新…", id: "update") { [weak self] in self?.performFromMenu("update") }
        add("打开发行页面") { [weak self] in self?.openRelease() }
        menu.addItem(NSMenuItem.separator())
        add("退出 NYIST Connect", "q") { [weak self] in self?.quit() }
        item.menu = menu
        // Published values are delivered before assignment; render on the next main-queue turn.
        model.objectWillChange.receive(on: DispatchQueue.main).sink { [weak self] _ in
            self?.refreshMenu()
        }.store(in: &subscriptions)
        model.$updateResult.compactMap { $0 }.receive(on: DispatchQueue.main).sink { [weak self] text in
            guard self != nil else { return }
            let alert = NSAlert()
            alert.messageText = "检查更新"
            alert.informativeText = text
            alert.addButton(withTitle: "好")
            alert.addButton(withTitle: "发行页面")
            NSApp.activate(ignoringOtherApps: true)
            if alert.runModal() == .alertSecondButtonReturn { NSWorkspace.shared.open(ConnectionModel.releaseURL) }
        }.store(in: &subscriptions)
        refreshMenu()
        let mainMenu = NSMenu()
        let applicationItem = NSMenuItem(); mainMenu.addItem(applicationItem)
        let applicationMenu = NSMenu(); applicationItem.submenu = applicationMenu
        applicationMenu.addItem(MenuActionItem(title: "退出 NYIST Connect", key: "q") { [weak self] in self?.quit() })
        let editItem = NSMenuItem(); mainMenu.addItem(editItem)
        let editMenu = NSMenu(title: "编辑"); editItem.submenu = editMenu
        editMenu.addItem(withTitle: "撤销", action: Selector(("undo:")), keyEquivalent: "z")
        editMenu.addItem(withTitle: "剪切", action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        editMenu.addItem(withTitle: "复制", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        editMenu.addItem(withTitle: "粘贴", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        editMenu.addItem(withTitle: "全选", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        NSApp.mainMenu = mainMenu
        model.load {
            if self.model.loaded && self.model.startMinimized {
                NSApp.setActivationPolicy(.accessory)
            } else { self.showWindow() }
        }
    }
    private func refreshMenu() {
        item.button?.title = " NYIST · " + model.statusText
        let symbol = model.busy ? "ellipsis.circle" : (model.keepingAlive ? "arrow.triangle.2.circlepath" : (model.online == true ? "checkmark.circle" : "network"))
        item.button?.image = NSImage(systemSymbolName: symbol, accessibilityDescription: model.statusText)
        item.button?.imagePosition = .imageLeading
        item.button?.toolTip = model.message
        let ready = model.loaded && !model.busy && !terminating
        actionItems["connect"]?.isEnabled = ready && !model.keepingAlive
        actionItems["status"]?.isEnabled = ready
        actionItems["disconnect"]?.isEnabled = ready
        actionItems["stop"]?.isEnabled = ready && model.keepingAlive
        actionItems["update"]?.isEnabled = !model.busy && !terminating
    }
    func menuWillOpen(_ menu: NSMenu) { refreshMenu() }
    private func performFromMenu(_ action: String) {
        showWindow()
        model.perform(action)
    }
    @objc private func openRelease() { NSWorkspace.shared.open(ConnectionModel.releaseURL) }
    @objc private func disconnect() {
        showWindow()
        let alert = NSAlert()
        alert.messageText = "确认断开校园网？"
        alert.informativeText = "将停止保活并注销校园网，网络连接可能中断。"
        alert.alertStyle = .warning
        alert.addButton(withTitle: "取消")
        alert.addButton(withTitle: "断开")
        NSApp.activate(ignoringOtherApps: true)
        if alert.runModal() == .alertSecondButtonReturn { model.perform("disconnect") }
    }
    @objc private func showWindow() {
        NSApp.setActivationPolicy(.regular)
        NSApp.activate(ignoringOtherApps: true)
        if window.isMiniaturized { window.deminiaturize(nil) }
        window.makeKeyAndOrderFront(nil)
        window.orderFrontRegardless()
    }
    @objc private func quit() { NSApp.terminate(nil) }
    func windowShouldClose(_ sender: NSWindow) -> Bool {
        sender.orderOut(nil)
        NSApp.setActivationPolicy(.accessory)
        return false
    }
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool { showWindow(); return true }
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        guard !terminating else { return .terminateLater }
        terminating = true
        model.shutdown {
            if self.lockFD >= 0 { close(self.lockFD); self.lockFD = -1 }
            NSApp.reply(toApplicationShouldTerminate: true)
        }
        return .terminateLater
    }
}

@main
struct NYISTMain {
    static func main() {
        let app = NSApplication.shared
        let delegate = AppDelegate()
        app.delegate = delegate
        app.setActivationPolicy(.regular)
        withExtendedLifetime(delegate) { app.run() }
    }
}
