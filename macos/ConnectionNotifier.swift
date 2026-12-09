import Foundation
import UserNotifications

protocol ConnectionNotificationService {
    func permission(_ completion: @escaping (UNAuthorizationStatus) -> Void)
    func authorize(_ completion: @escaping (Bool) -> Void)
    func post(title: String, body: String)
}

final class SystemConnectionNotifications: NSObject, ConnectionNotificationService, UNUserNotificationCenterDelegate {
    private let center: UNUserNotificationCenter

    override init() {
        center = UNUserNotificationCenter.current()
        super.init()
        center.delegate = self
    }

    func permission(_ completion: @escaping (UNAuthorizationStatus) -> Void) {
        center.getNotificationSettings { completion($0.authorizationStatus) }
    }
    func authorize(_ completion: @escaping (Bool) -> Void) {
        center.requestAuthorization(options: [.alert, .sound]) { granted, _ in completion(granted) }
    }
    func post(title: String, body: String) {
        let content = UNMutableNotificationContent()
        content.title = title
        content.body = body
        content.sound = .default
        center.add(UNNotificationRequest(identifier: UUID().uuidString, content: content, trigger: nil))
    }
    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void) {
        completionHandler([.banner, .sound])
    }
}

final class ConnectionNotifier {
    private let service: ConnectionNotificationService
    init(service: ConnectionNotificationService) { self.service = service }

    func connected(network: String, manual: Bool) {
        let name = ["nyist-tec", "nyist-stu"].contains(network) ? network : "校园网"
        let mode = manual ? "手动模式" : (network == "auto" ? "自动识别模式" : "自动切换模式")
        let body = "已连接 \(name) · \(mode)"
        service.permission { [service] status in
            switch status {
            case .authorized, .provisional:
                service.post(title: "NYIST Connect", body: body)
            case .notDetermined:
                service.authorize { granted in
                    if granted { service.post(title: "NYIST Connect", body: body) }
                }
            default: break // Respect a denial; do not repeatedly prompt.
            }
        }
    }
}
