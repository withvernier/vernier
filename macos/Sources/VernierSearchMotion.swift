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
    var highlightColor: CGColor? { indicator.backgroundColor }
    var isMoving: Bool { indicator.animation(forKey: Self.travel) != nil }

    private static let departure = "search.departure"
    private(set) var outgoing: NSPanel?
    private var interruptedOpacity: Float?

    func present(_ window: NSPanel) {
        interruptClose(window)
        window.animationBehavior = .none
        let start = interruptedOpacity ?? 0
        interruptedOpacity = nil
        guard let layer = window.contentView?.layer else { return }
        layer.removeAnimation(forKey: Self.arrival)
        guard !reduceMotion() else { return }
        animate(layer, from: start, to: 1)
    }

    private func animate(_ layer: CALayer, from: Float, to: Float) {
        let arriving = to == 1
        let duration = (arriving ? 0.21 : 0.145) * max(0.35, Double(abs(to - from)))
        let opacity = CABasicAnimation(keyPath: "opacity")
        opacity.fromValue = from
        opacity.toValue = to
        opacity.duration = duration
        // Layer-backed AppKit views can have an off-centre anchor. Keep the
        // optical centre fixed as the panel settles into its final position.
        func pose(_ progress: Float) -> CATransform3D {
            let rest = CGFloat(1 - progress)
            let inset = 0.016 * rest
            let dx = layer.bounds.width * (0.5 - layer.anchorPoint.x) * inset
            let dy = layer.bounds.height * (0.5 - layer.anchorPoint.y) * inset
            let shift = (layer.isGeometryFlipped ? 7 : -7) * rest
            return CATransform3DScale(CATransform3DMakeTranslation(dx, dy + shift, 0), 1 - inset, 1 - inset, 1)
        }
        let transform = CABasicAnimation(keyPath: "transform")
        transform.fromValue = NSValue(caTransform3D: pose(from))
        transform.toValue = NSValue(caTransform3D: pose(to))
        transform.duration = duration
        let group = CAAnimationGroup()
        group.duration = duration
        group.animations = [opacity, transform]
        group.timingFunction = arriving
            ? CAMediaTimingFunction(controlPoints: 0.22, 0.75, 0.22, 1)
            : CAMediaTimingFunction(controlPoints: 0.35, 0, 0.65, 1)
        if !arriving {
            group.fillMode = .forwards
            group.isRemovedOnCompletion = false
        }
        layer.add(group, forKey: arriving ? Self.arrival : Self.departure)
    }

    func close(_ window: NSPanel, selecting: Bool, cleanup: @escaping () -> Void = {}) {
        guard outgoing == nil else { return }
        window.animationBehavior = .none
        let view = window.contentView
        let start = view?.layer?.presentation()?.opacity ?? 1
        view?.layer?.removeAnimation(forKey: Self.arrival)
        let visible = window.isVisible && window.isOnActiveSpace
        if window.isVisible { window.orderOut(nil) }
        guard visible, !selecting, !reduceMotion(), start > 0, let view, view.layer != nil else {
            cleanup()
            return
        }

        // Release keyboard focus immediately. A passive panel carries the live
        // material during the fade, without capturing the screen or query.
        let exit = NSPanel(contentRect: window.frame, styleMask: [.borderless, .nonactivatingPanel],
                           backing: .buffered, defer: false)
        exit.animationBehavior = .none
        exit.collectionBehavior = window.collectionBehavior
        exit.hidesOnDeactivate = false
        exit.ignoresMouseEvents = true
        exit.isOpaque = false
        exit.backgroundColor = .clear
        exit.level = window.level
        exit.hasShadow = window.hasShadow
        exit.appearance = window.appearance
        window.contentView = nil
        exit.contentView = view
        outgoing = exit
        exit.orderFront(nil)
        CATransaction.begin()
        CATransaction.setCompletionBlock { [weak self, weak exit, weak window] in
            Task { @MainActor in
                guard let exit else { return }
                guard let self, self.outgoing === exit, let window else {
                    exit.orderOut(nil)
                    return
                }
                self.restore(window, from: exit)
                cleanup()
            }
        }
        if let layer = view.layer { animate(layer, from: start, to: 0) }
        CATransaction.commit()
    }

    func interruptClose(_ window: NSPanel) {
        guard let exit = outgoing else { return }
        interruptedOpacity = exit.contentView?.layer?.presentation()?.opacity
        restore(window, from: exit)
    }

    private func restore(_ window: NSPanel, from exit: NSPanel) {
        outgoing = nil
        exit.orderOut(nil)
        let view = exit.contentView
        view?.layer?.removeAnimation(forKey: Self.departure)
        exit.contentView = nil
        window.contentView = view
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

    func refreshAppearance(for table: NSTableView) {
        guard indicator.superlayer === table.layer else { return }
        table.effectiveAppearance.performAsCurrentDrawingAppearance {
            indicator.backgroundColor = NSColor.labelColor.withAlphaComponent(0.08).cgColor
        }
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
        refreshAppearance(for: table)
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
