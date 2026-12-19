import AppKit
import QuartzCore

/// Animate presentation only. The field, selection and hit targets are immediately live.
@MainActor
final class VernierSearchMotion {
    private let reduceMotion: () -> Bool
    private let indicator = CALayer()
    private static let arrival = "search.arrival"
    private static let detail = "search.detail"
    private static let travel = "search.travel"

    init(reduceMotion: @escaping () -> Bool = { NSWorkspace.shared.accessibilityDisplayShouldReduceMotion }) {
        self.reduceMotion = reduceMotion
        indicator.cornerRadius = 9
        indicator.cornerCurve = .continuous
        indicator.actions = ["position": NSNull(), "bounds": NSNull(), "backgroundColor": NSNull()]
    }

    var selectionFrame: CGRect { indicator.frame }
    var isMoving: Bool { indicator.animation(forKey: Self.travel) != nil }

    func present(_ window: NSPanel) {
        window.animationBehavior = .none
        guard let layer = window.contentView?.layer else { return }
        layer.removeAnimation(forKey: Self.arrival)
        guard !reduceMotion() else { return }
        let opacity = CABasicAnimation(keyPath: "opacity")
        opacity.fromValue = 0
        opacity.toValue = 1
        let lift = CABasicAnimation(keyPath: "transform.translation.y")
        lift.fromValue = layer.isGeometryFlipped ? 6 : -6
        lift.toValue = 0
        let group = CAAnimationGroup()
        group.duration = 0.16
        opacity.duration = group.duration
        lift.duration = group.duration
        group.animations = [opacity, lift]
        group.timingFunction = CAMediaTimingFunction(name: .easeOut)
        layer.add(group, forKey: Self.arrival)
    }

    func close(_ window: NSPanel, selecting: Bool) {
        window.contentView?.layer?.removeAnimation(forKey: Self.arrival)
        // Let the window server animate the outgoing window. No delay, snapshot
        // or completion handler can keep the keyboard or hide a reopened panel.
        window.animationBehavior = selecting || reduceMotion() ? .none : .utilityWindow
        window.orderOut(nil)
    }

    func reset(_ preview: SearchPreview) {
        preview.details.layer?.removeAnimation(forKey: Self.detail)
        indicator.removeAnimation(forKey: Self.travel)
        indicator.removeFromSuperlayer()
    }

    func changePreview(_ preview: SearchPreview) {
        // Crossfading the entire vibrant column also composites its separator
        // and background. Only animate the new text, inset from all four edges.
        guard let layer = preview.details.layer else { return }
        layer.removeAnimation(forKey: Self.detail)
        guard !preview.isHidden, !reduceMotion() else { return }
        let fade = CABasicAnimation(keyPath: "opacity")
        fade.fromValue = 0.55
        fade.toValue = 1
        fade.duration = 0.12
        fade.timingFunction = CAMediaTimingFunction(name: .easeOut)
        layer.add(fade, forKey: Self.detail)
    }

    func highlight(_ rect: CGRect, in table: NSTableView) {
        guard let layer = table.layer else { return }
        let target = rect.insetBy(dx: 1, dy: 1)
        let previous = indicator.presentation()?.frame ?? indicator.frame
        let attached = indicator.superlayer === layer
        let distance = abs(previous.midY - target.midY)
        let slide = attached && distance > 0 && distance < 2 * max(previous.height, target.height)
            && table.visibleRect.intersects(previous) && !reduceMotion()
        indicator.removeAnimation(forKey: Self.travel)
        if !attached { layer.insertSublayer(indicator, at: 0) }
        table.effectiveAppearance.performAsCurrentDrawingAppearance {
            indicator.backgroundColor = NSColor.labelColor.withAlphaComponent(0.08).cgColor
        }
        indicator.frame = target
        guard slide else { return }
        // Retarget from the current presentation when the user holds an arrow key.
        let position = CABasicAnimation(keyPath: "position")
        position.fromValue = CGPoint(x: previous.midX, y: previous.midY)
        position.toValue = indicator.position
        let size = CABasicAnimation(keyPath: "bounds.size")
        size.fromValue = previous.size
        size.toValue = target.size
        let group = CAAnimationGroup()
        group.duration = 0.105
        position.duration = group.duration
        size.duration = group.duration
        group.animations = [position, size]
        group.timingFunction = CAMediaTimingFunction(controlPoints: 0.2, 0.7, 0.25, 1)
        indicator.add(group, forKey: Self.travel)
    }
}
