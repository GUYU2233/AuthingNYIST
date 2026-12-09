import Foundation
import Combine
import ServiceManagement

protocol LoginItemService {
    var status: SMAppService.Status { get }
    func register() throws
    func unregister() throws
}

extension SMAppService: LoginItemService {}

// System registration is the source of truth; do not persist a second Boolean
// in the network configuration, which can disagree with System Settings.
final class LoginItemModel: ObservableObject {
    @Published private(set) var status: SMAppService.Status = .notRegistered
    @Published private(set) var changing = false
    @Published private(set) var feedback: String? = nil
    private let service: LoginItemService

    init(service: LoginItemService = SMAppService.mainApp) {
        self.service = service
        refresh()
    }

    var requested: Bool { status == .enabled || status == .requiresApproval }
    var statusText: String {
        switch status {
        case .enabled: return "已开启，下次登录 macOS 时自动启动。"
        case .requiresApproval: return "等待系统批准，请在“管理登录项…”中允许本应用。"
        case .notRegistered: return "未开启。更改立即生效，无需点击保存。"
        case .notFound: return "系统未找到应用，请将软件安装到“应用程序”后重试。"
        @unknown default: return "无法确认登录项状态，请在系统设置中检查。"
        }
    }

    func refresh() { status = service.status }

    func setEnabled(_ enabled: Bool) {
        guard !changing else { return }
        changing = true
        defer { changing = false }
        do {
            let current = service.status
            if enabled {
                if current != .enabled && current != .requiresApproval { try service.register() }
            } else if current != .notRegistered {
                try service.unregister()
            }
            feedback = nil
        } catch {
            feedback = "更改登录项失败。请确认软件位于“应用程序”中，或通过“管理登录项…”检查系统设置后重试。"
        }
        // Registration can succeed but require approval. Never assume success
        // means enabled, and restore the actual switch state after an error.
        refresh()
    }
}
