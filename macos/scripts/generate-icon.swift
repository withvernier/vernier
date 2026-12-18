import AppKit
import CoreGraphics
import Foundation

func renderVernierIcon(size: Int) -> NSImage {
    let s = CGFloat(size)
    let image = NSImage(size: NSSize(width: s, height: s))
    image.lockFocus()
    guard let ctx = NSGraphicsContext.current?.cgContext else {
        image.unlockFocus()
        return image
    }

    ctx.setAllowsAntialiasing(true)
    ctx.setShouldAntialias(true)
    ctx.interpolationQuality = .high

    // macOS HIG squircle inset (~9.8% padding around 824/1024 tile)
    let pad = s * 0.0976
    let tileRect = CGRect(x: pad, y: pad, width: s - pad * 2, height: s - pad * 2)
    let corner = tileRect.width * 0.2237
    let tilePath = CGPath(
        roundedRect: tileRect,
        cornerWidth: corner,
        cornerHeight: corner,
        transform: nil
    )

    // Soft ambient shadow beneath squircle
    ctx.saveGState()
    ctx.setShadow(
        offset: CGSize(width: 0, height: -s * 0.022),
        blur: s * 0.042,
        color: CGColor(red: 0, green: 0, blue: 0, alpha: 0.42)
    )
    ctx.addPath(tilePath)
    ctx.setFillColor(CGColor(red: 0.11, green: 0.12, blue: 0.145, alpha: 1))
    ctx.fillPath()
    ctx.restoreGState()

    // Clip to squircle for brushed smoked-titanium fill
    ctx.saveGState()
    ctx.addPath(tilePath)
    ctx.clip()

    drawTileLighting(in: ctx, tileRect: tileRect)
    drawVernierScales(in: ctx, tileRect: tileRect)

    // Inner specular rim stroke
    ctx.setStrokeColor(CGColor(red: 1.0, green: 1.0, blue: 1.0, alpha: 0.14))
    ctx.setLineWidth(max(1.0, s * 0.0035))
    ctx.addPath(tilePath)
    ctx.strokePath()

    ctx.restoreGState()
    image.unlockFocus()
    return image
}

private func drawTileLighting(in ctx: CGContext, tileRect: CGRect) {
    let cs = CGColorSpaceCreateDeviceRGB()
    let bgColors = [
        CGColor(red: 0.195, green: 0.205, blue: 0.238, alpha: 1.0),
        CGColor(red: 0.122, green: 0.130, blue: 0.155, alpha: 1.0),
        CGColor(red: 0.088, green: 0.094, blue: 0.114, alpha: 1.0),
    ] as CFArray
    if let grad = CGGradient(colorsSpace: cs, colors: bgColors, locations: [0.0, 0.52, 1.0]) {
        ctx.drawLinearGradient(
            grad,
            start: CGPoint(x: tileRect.midX, y: tileRect.maxY),
            end: CGPoint(x: tileRect.midX, y: tileRect.minY),
            options: []
        )
    }

    // Subtle radial top-center specular sheen
    let sheenColors = [
        CGColor(red: 1.0, green: 1.0, blue: 1.0, alpha: 0.09),
        CGColor(red: 1.0, green: 1.0, blue: 1.0, alpha: 0.0),
    ] as CFArray
    if let sheen = CGGradient(colorsSpace: cs, colors: sheenColors, locations: [0.0, 1.0]) {
        ctx.drawRadialGradient(
            sheen,
            startCenter: CGPoint(x: tileRect.midX, y: tileRect.maxY * 0.94),
            startRadius: 0,
            endCenter: CGPoint(x: tileRect.midX, y: tileRect.maxY * 0.82),
            endRadius: tileRect.width * 0.65,
            options: []
        )
    }

    // Subtle emerald calibration glow behind the locked cursor
    let cursorX = tileRect.minX + tileRect.width * 0.615
    let glowColors = [
        CGColor(red: 0.24, green: 0.84, blue: 0.58, alpha: 0.22),
        CGColor(red: 0.24, green: 0.84, blue: 0.58, alpha: 0.0),
    ] as CFArray
    if let glow = CGGradient(colorsSpace: cs, colors: glowColors, locations: [0.0, 1.0]) {
        ctx.drawRadialGradient(
            glow,
            startCenter: CGPoint(x: cursorX, y: tileRect.midY),
            startRadius: 0,
            endCenter: CGPoint(x: cursorX, y: tileRect.midY),
            endRadius: tileRect.width * 0.34,
            options: []
        )
    }
}

private func drawVernierScales(in ctx: CGContext, tileRect: CGRect) {
    // Helper mapping normalized 32x32 mark coordinates (top-down) into CoreGraphics (bottom-up)
    let markInset = tileRect.width * 0.14
    let markRect = tileRect.insetBy(dx: markInset, dy: markInset)
    func pt(_ nx: CGFloat, _ ny: CGFloat) -> CGPoint {
        CGPoint(
            x: markRect.minX + (nx / 32.0) * markRect.width,
            y: markRect.maxY - (ny / 32.0) * markRect.height
        )
    }

    ctx.setLineCap(.round)
    ctx.setLineJoin(.round)

    // Upper main scale (Warm Alabaster Silver)
    ctx.setStrokeColor(CGColor(red: 0.945, green: 0.941, blue: 0.925, alpha: 1.0))
    ctx.setLineWidth(markRect.width * 0.064)
    ctx.move(to: pt(4, 12.2))
    ctx.addLine(to: pt(28, 12.2))
    let upperTicks: [(CGFloat, CGFloat)] = [(7.5, 7.2), (13.0, 9.0), (19.0, 7.2), (24.5, 9.0)]
    for (tx, topY) in upperTicks {
        ctx.move(to: pt(tx, topY))
        ctx.addLine(to: pt(tx, 12.2))
    }
    ctx.strokePath()

    // Lower vernier scale (Brushed Muted Titanium)
    ctx.setStrokeColor(CGColor(red: 0.62, green: 0.645, blue: 0.70, alpha: 0.92))
    ctx.setLineWidth(markRect.width * 0.060)
    ctx.move(to: pt(4, 19.8))
    ctx.addLine(to: pt(28, 19.8))
    let lowerTicks: [(CGFloat, CGFloat)] = [(9.6, 24.6), (14.5, 22.8), (19.0, 24.8), (23.6, 22.8)]
    for (tx, botY) in lowerTicks {
        ctx.move(to: pt(tx, 19.8))
        ctx.addLine(to: pt(tx, botY))
    }
    ctx.strokePath()

    // Precision Emerald Zero-Calibration Cursor
    ctx.saveGState()
    ctx.setShadow(
        offset: .zero,
        blur: markRect.width * 0.06,
        color: CGColor(red: 0.28, green: 0.88, blue: 0.62, alpha: 0.55)
    )
    ctx.setStrokeColor(CGColor(red: 0.34, green: 0.87, blue: 0.63, alpha: 1.0))
    ctx.setLineWidth(markRect.width * 0.072)
    ctx.move(to: pt(19.0, 6.8))
    ctx.addLine(to: pt(19.0, 25.2))
    ctx.strokePath()
    ctx.restoreGState()
}

func savePNG(_ image: NSImage, to url: URL, pixelSize: Int) throws {
    guard let rep = NSBitmapImageRep(
        bitmapDataPlanes: nil,
        pixelsWide: pixelSize,
        pixelsHigh: pixelSize,
        bitsPerSample: 8,
        samplesPerPixel: 4,
        hasAlpha: true,
        isPlanar: false,
        colorSpaceName: .deviceRGB,
        bytesPerRow: 0,
        bitsPerPixel: 0
    ) else {
        throw NSError(domain: "VernierIcon", code: 1)
    }
    rep.size = NSSize(width: pixelSize, height: pixelSize)
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
    image.draw(
        in: NSRect(x: 0, y: 0, width: pixelSize, height: pixelSize),
        from: .zero,
        operation: .copy,
        fraction: 1.0
    )
    NSGraphicsContext.restoreGraphicsState()
    guard let data = rep.representation(using: .png, properties: [:]) else {
        throw NSError(domain: "VernierIcon", code: 2)
    }
    try data.write(to: url)
}

guard CommandLine.arguments.count >= 2 else {
    fputs("Usage: generate-icon.swift <output.iconset>\n", stderr)
    exit(1)
}

let outDir = URL(fileURLWithPath: CommandLine.arguments[1], isDirectory: true)
try FileManager.default.createDirectory(at: outDir, withIntermediateDirectories: true)

let master = renderVernierIcon(size: 1024)
let specs: [(String, Int)] = [
    ("icon_16x16.png", 16),
    ("icon_16x16@2x.png", 32),
    ("icon_32x32.png", 32),
    ("icon_32x32@2x.png", 64),
    ("icon_128x128.png", 128),
    ("icon_128x128@2x.png", 256),
    ("icon_256x256.png", 256),
    ("icon_256x256@2x.png", 512),
    ("icon_512x512.png", 512),
    ("icon_512x512@2x.png", 1024),
]

for (name, px) in specs {
    try savePNG(master, to: outDir.appendingPathComponent(name), pixelSize: px)
}
print("Generated \(specs.count) iconset PNGs at \(outDir.path)")
