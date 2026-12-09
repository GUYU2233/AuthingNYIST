import AppKit

// The menu retains each item, and each item handles its own target/action.
// Run work after AppKit leaves menu tracking, especially activation and alerts.
final class MenuActionItem: NSMenuItem {
    private let handler: () -> Void

    init(title: String, key: String = "", handler: @escaping () -> Void) {
        self.handler = handler
        super.init(title: title, action: nil, keyEquivalent: key)
        target = self
        action = #selector(invoke(_:))
    }

    required init(coder: NSCoder) { fatalError("MenuActionItem is created programmatically") }

    @objc private func invoke(_ sender: NSMenuItem) {
        let handler = self.handler
        RunLoop.main.perform(inModes: [.default]) { handler() }
    }
}
