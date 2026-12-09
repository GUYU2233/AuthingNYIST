import AppKit
import ServiceManagement
import UserNotifications

private enum TestError: Error { case failed }

private final class FakeLoginService: LoginItemService {
    var status: SMAppService.Status = .notRegistered
    var nextStatus: SMAppService.Status = .enabled
    var fail = false
    var registrations = 0
    var removals = 0
    func register() throws {
        registrations += 1
        if fail { throw TestError.failed }
        status = nextStatus
    }
    func unregister() throws {
        removals += 1
        if fail { throw TestError.failed }
        status = .notRegistered
    }
}

private final class FakeNotifications: ConnectionNotificationService {
    var status: UNAuthorizationStatus = .authorized
    var granted = true
    var prompts = 0
    var posted: [String] = []
    func permission(_ completion: @escaping (UNAuthorizationStatus) -> Void) { completion(status) }
    func authorize(_ completion: @escaping (Bool) -> Void) { prompts += 1; completion(granted) }
    func post(title: String, body: String) { posted.append(body) }
}

@main struct DesktopTests {
    static func main() {
        let app = NSApplication.shared
        app.setActivationPolicy(.prohibited)
        testLoginItems()
        testNotifications()
        testMenuDispatch(app)
        print("PASS: login-item states, notification authorization, AppKit menu target/action dispatch")
    }

    static func testLoginItems() {
        let service = FakeLoginService()
        let model = LoginItemModel(service: service)
        precondition(!model.requested)
        model.setEnabled(true)
        precondition(model.requested && model.status == .enabled && service.registrations == 1)
        model.setEnabled(true)
        precondition(service.registrations == 1)
        model.setEnabled(false)
        precondition(!model.requested && service.removals == 1)
        service.nextStatus = .requiresApproval
        model.setEnabled(true)
        precondition(model.requested && model.status == .requiresApproval)
        service.fail = true
        model.setEnabled(false)
        precondition(model.requested && model.feedback != nil && !model.changing)
        service.fail = false
        model.setEnabled(false)
        precondition(!model.requested && model.feedback == nil)
        service.fail = true
        model.setEnabled(true)
        precondition(!model.requested && model.feedback != nil)
        service.status = .enabled // A user changes System Settings independently.
        model.refresh()
        precondition(model.requested)
    }

    static func testNotifications() {
        let service = FakeNotifications()
        let notifier = ConnectionNotifier(service: service)
        notifier.connected(network: "nyist-tec", manual: true)
        notifier.connected(network: "nyist-stu", manual: false)
        precondition(service.posted == ["已连接 nyist-tec · 手动模式", "已连接 nyist-stu · 自动切换模式"])
        precondition(service.prompts == 0)
        service.status = .notDetermined
        notifier.connected(network: "auto", manual: false)
        precondition(service.prompts == 1 && service.posted.last == "已连接 校园网 · 自动识别模式")
        service.granted = false
        let count = service.posted.count
        notifier.connected(network: "nyist-tec", manual: true)
        precondition(service.posted.count == count)
        service.status = .denied
        let prompts = service.prompts
        notifier.connected(network: "nyist-tec", manual: true)
        precondition(service.posted.count == count && service.prompts == prompts)
    }

    static func testMenuDispatch(_ app: NSApplication) {
        let menu = NSMenu()
        var fired: [String] = []
        let names = ["settings", "connect", "status", "disconnect", "stop", "update", "release", "quit"]
        for name in names { menu.addItem(MenuActionItem(title: name) { fired.append(name) }) }
        for entry in menu.items {
            guard let action = entry.action else { preconditionFailure("Missing menu selector") }
            precondition(app.sendAction(action, to: entry.target, from: entry), "AppKit rejected menu target/action")
        }
        precondition(fired.isEmpty, "Actions ran during menu tracking")
        let deadline = Date().addingTimeInterval(1)
        while fired.count < names.count && Date() < deadline {
            RunLoop.main.run(mode: .default, before: Date().addingTimeInterval(0.01))
        }
        precondition(fired == names, "A menu action failed to reach its handler")
    }
}
