// 运行：swift macapp/make-app-icon.swift
// 生成 GeminiDeck 的 macapp/assets/AppIcon-1024.png 与 macapp/assets/AppIcon.icns。
// 视觉元素：Gemini 经典蓝紫青渐变四芒星（双子伴星）+ 底部磨砂控制甲板（Deck）三代理指示灯。

import AppKit
import CoreGraphics
import UniformTypeIdentifiers

enum IconSpec {
    static let canvas: CGFloat = 1024
    static let insetRatio: CGFloat = 0.08
    static let cornerRatio: CGFloat = 0.224

    static let inset = canvas * insetRatio
    static let side = canvas - inset * 2
    static let radius = side * cornerRatio

    // Gemini 标志性蓝-紫-青色板
    static let geminiBlue = (CGFloat(0.29), CGFloat(0.55), CGFloat(1.00))    // #4A8CFF
    static let geminiViolet = (CGFloat(0.61), CGFloat(0.45), CGFloat(1.00))  // #9B72FF
    static let geminiCyan = (CGFloat(0.28), CGFloat(0.86), CGFloat(0.95))    // #47DBF2
    static let deckEmerald = (CGFloat(0.24), CGFloat(0.84), CGFloat(0.64))   // #3DD6A3
    static let deckAmber = (CGFloat(1.00), CGFloat(0.71), CGFloat(0.34))     // #FFB557

    static let noiseSeed: UInt64 = 0x9E37_79B9_7F4A_7C15
}

func rgba(_ color: (CGFloat, CGFloat, CGFloat), _ alpha: CGFloat) -> CGColor {
    CGColor(colorSpace: CGColorSpace(name: CGColorSpace.sRGB)!, components: [color.0, color.1, color.2, alpha])!
}

func mixed(_ a: (CGFloat, CGFloat, CGFloat), _ b: (CGFloat, CGFloat, CGFloat), _ t: CGFloat) -> (CGFloat, CGFloat, CGFloat) {
    (a.0 + (b.0 - a.0) * t, a.1 + (b.1 - a.1) * t, a.2 + (b.2 - a.2) * t)
}

private func iconContext(size: Int) -> CGContext {
    let context = CGContext(
        data: nil,
        width: size,
        height: size,
        bitsPerComponent: 8,
        bytesPerRow: 0,
        space: CGColorSpace(name: CGColorSpace.sRGB)!,
        bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
    )!
    context.interpolationQuality = .high
    context.setAllowsAntialiasing(true)
    context.setShouldAntialias(true)
    return context
}

private func squirclePath() -> CGPath {
    CGPath(
        roundedRect: CGRect(x: IconSpec.inset, y: IconSpec.inset, width: IconSpec.side, height: IconSpec.side),
        cornerWidth: IconSpec.radius,
        cornerHeight: IconSpec.radius,
        transform: nil
    )
}

private func localToCanvas(_ point: CGPoint) -> CGPoint {
    CGPoint(x: point.x + IconSpec.inset, y: point.y + IconSpec.inset)
}

private struct XorShift {
    var state: UInt64
    mutating func next() -> UInt64 {
        state ^= state << 13
        state ^= state >> 7
        state ^= state << 17
        return state
    }
}

private func noiseImage() -> CGImage {
    let size = 256
    var generator = XorShift(state: IconSpec.noiseSeed)
    var pixels = [UInt8](repeating: 0, count: size * size * 4)
    for index in 0..<(size * size) {
        let value = UInt8(generator.next() % 256)
        let alpha = UInt8(generator.next() % 18)
        pixels[index * 4] = UInt8(Int(value) * Int(alpha) / 255)
        pixels[index * 4 + 1] = pixels[index * 4]
        pixels[index * 4 + 2] = pixels[index * 4]
        pixels[index * 4 + 3] = alpha
    }
    let context = CGContext(
        data: &pixels,
        width: size,
        height: size,
        bitsPerComponent: 8,
        bytesPerRow: size * 4,
        space: CGColorSpace(name: CGColorSpace.sRGB)!,
        bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
    )!
    return context.makeImage()!
}

/// 生成经典 Gemini 四芒星矢量路径（平滑内凹贝塞尔曲线）
private func sparklePath(center: CGPoint, radius r: CGFloat, waist: CGFloat = 0.20) -> CGPath {
    let p = CGMutablePath()
    let top = CGPoint(x: center.x, y: center.y + r)
    let right = CGPoint(x: center.x + r, y: center.y)
    let bottom = CGPoint(x: center.x, y: center.y - r)
    let left = CGPoint(x: center.x - r, y: center.y)

    let k = r * waist
    p.move(to: top)
    p.addCurve(
        to: right,
        control1: CGPoint(x: center.x + k * 0.42, y: center.y + k * 1.45),
        control2: CGPoint(x: center.x + k * 1.45, y: center.y + k * 0.42)
    )
    p.addCurve(
        to: bottom,
        control1: CGPoint(x: center.x + k * 1.45, y: center.y - k * 0.42),
        control2: CGPoint(x: center.x + k * 0.42, y: center.y - k * 1.45)
    )
    p.addCurve(
        to: left,
        control1: CGPoint(x: center.x - k * 0.42, y: center.y - k * 1.45),
        control2: CGPoint(x: center.x - k * 1.45, y: center.y - k * 0.42)
    )
    p.addCurve(
        to: top,
        control1: CGPoint(x: center.x - k * 1.45, y: center.y + k * 0.42),
        control2: CGPoint(x: center.x - k * 0.42, y: center.y + k * 1.45)
    )
    p.closeSubpath()
    return p
}

private func drawGlowDot(_ context: CGContext, center: CGPoint, radius: CGFloat, color: (CGFloat, CGFloat, CGFloat), glow: Bool) {
    if glow {
        let gR = radius * 2.5
        context.saveGState()
        let grad = CGGradient(
            colorsSpace: CGColorSpace(name: CGColorSpace.sRGB),
            colors: [rgba(color, 0.55), rgba(color, 0.0)] as CFArray,
            locations: [0, 1]
        )!
        context.drawRadialGradient(grad, startCenter: center, startRadius: 0, endCenter: center, endRadius: gR, options: [])
        context.restoreGState()
    }
    let rect = CGRect(x: center.x - radius, y: center.y - radius, width: radius * 2, height: radius * 2)
    let fill = CGGradient(
        colorsSpace: CGColorSpace(name: CGColorSpace.sRGB),
        colors: [rgba(mixed(color, (1, 1, 1), 0.5), 1), rgba(color, 1)] as CFArray,
        locations: [0, 1]
    )!
    context.saveGState()
    context.addEllipse(in: rect)
    context.clip()
    context.drawRadialGradient(
        fill,
        startCenter: CGPoint(x: center.x - radius * 0.25, y: center.y + radius * 0.25),
        startRadius: 0,
        endCenter: center,
        endRadius: radius * 1.1,
        options: []
    )
    context.restoreGState()
}

func drawIcon(into context: CGContext, size: Int) {
    let scale = CGFloat(size) / IconSpec.canvas
    let renderGlow = size >= 128

    context.saveGState()
    context.scaleBy(x: scale, y: scale)

    let path = squirclePath()
    context.saveGState()
    context.addPath(path)
    context.clip()

    // 1. 深空靛蓝背景渐变
    let bg = CGGradient(
        colorsSpace: CGColorSpace(name: CGColorSpace.sRGB),
        colors: [
            CGColor(red: 0.075, green: 0.105, blue: 0.220, alpha: 1), // #131B38
            CGColor(red: 0.043, green: 0.055, blue: 0.125, alpha: 1), // #0B0E20
        ] as CFArray,
        locations: [0, 1]
    )!
    context.drawLinearGradient(
        bg,
        start: CGPoint(x: IconSpec.inset, y: IconSpec.inset + IconSpec.side),
        end: CGPoint(x: IconSpec.inset + IconSpec.side, y: IconSpec.inset),
        options: []
    )

    // 2. Gemini 星芒背后的蓝紫极光光晕
    let mainStarCenter = localToCanvas(CGPoint(x: IconSpec.side * 0.47, y: IconSpec.side * 0.59))
    let aurora = CGGradient(
        colorsSpace: CGColorSpace(name: CGColorSpace.sRGB),
        colors: [
            rgba(IconSpec.geminiViolet, 0.26),
            rgba(IconSpec.geminiBlue, 0.14),
            rgba(IconSpec.geminiCyan, 0.0),
        ] as CFArray,
        locations: [0, 0.48, 1]
    )!
    context.drawRadialGradient(
        aurora,
        startCenter: mainStarCenter,
        startRadius: 10,
        endCenter: mainStarCenter,
        endRadius: IconSpec.side * 0.65,
        options: []
    )

    // 3. 轻噪点与顶部柔和反光
    context.draw(noiseImage(), in: CGRect(x: 0, y: 0, width: IconSpec.canvas, height: IconSpec.canvas))
    let topLight = CGGradient(
        colorsSpace: CGColorSpace(name: CGColorSpace.sRGB),
        colors: [rgba((1, 1, 1), 0.09), rgba((1, 1, 1), 0.0)] as CFArray,
        locations: [0, 1]
    )!
    context.drawLinearGradient(
        topLight,
        start: CGPoint(x: 0, y: IconSpec.inset + IconSpec.side),
        end: CGPoint(x: 0, y: IconSpec.inset + IconSpec.side * 0.48),
        options: []
    )

    // 4. 主 Gemini 四芒星（蓝 → 紫 → 青渐变 + 柔光外晕）
    let mainRadius: CGFloat = 248
    let starPath = sparklePath(center: mainStarCenter, radius: mainRadius, waist: 0.22)
    if renderGlow {
        context.saveGState()
        context.setShadow(offset: .zero, blur: 54 * scale, color: rgba(IconSpec.geminiBlue, 0.58))
        context.addPath(starPath)
        context.setFillColor(rgba(IconSpec.geminiBlue, 0.35))
        context.fillPath()
        context.restoreGState()
    }

    context.saveGState()
    context.addPath(starPath)
    context.clip()
    let starGrad = CGGradient(
        colorsSpace: CGColorSpace(name: CGColorSpace.sRGB),
        colors: [
            rgba(IconSpec.geminiCyan, 1.0),
            rgba(IconSpec.geminiBlue, 1.0),
            rgba(IconSpec.geminiViolet, 1.0),
        ] as CFArray,
        locations: [0, 0.52, 1]
    )!
    context.drawLinearGradient(
        starGrad,
        start: CGPoint(x: mainStarCenter.x - mainRadius * 0.7, y: mainStarCenter.y + mainRadius * 0.8),
        end: CGPoint(x: mainStarCenter.x + mainRadius * 0.7, y: mainStarCenter.y - mainRadius * 0.8),
        options: []
    )
    // 中心星核高光
    let coreGlow = CGGradient(
        colorsSpace: CGColorSpace(name: CGColorSpace.sRGB),
        colors: [rgba((1, 1, 1), 0.72), rgba((1, 1, 1), 0.0)] as CFArray,
        locations: [0, 1]
    )!
    context.drawRadialGradient(
        coreGlow,
        startCenter: mainStarCenter,
        startRadius: 0,
        endCenter: mainStarCenter,
        endRadius: mainRadius * 0.48,
        options: []
    )
    context.restoreGState()

    // 5. 双子伴星（右上小四芒星，呼应 Gemini 双子座意象）
    let twinCenter = localToCanvas(CGPoint(x: IconSpec.side * 0.74, y: IconSpec.side * 0.76))
    let twinRadius: CGFloat = 78
    let twinPath = sparklePath(center: twinCenter, radius: twinRadius, waist: 0.24)
    context.saveGState()
    if renderGlow {
        context.setShadow(offset: .zero, blur: 24 * scale, color: rgba(IconSpec.geminiCyan, 0.65))
    }
    context.addPath(twinPath)
    context.clip()
    let twinGrad = CGGradient(
        colorsSpace: CGColorSpace(name: CGColorSpace.sRGB),
        colors: [rgba((1, 1, 1), 0.95), rgba(IconSpec.geminiCyan, 0.95)] as CFArray,
        locations: [0, 1]
    )!
    context.drawLinearGradient(
        twinGrad,
        start: CGPoint(x: twinCenter.x, y: twinCenter.y + twinRadius),
        end: CGPoint(x: twinCenter.x, y: twinCenter.y - twinRadius),
        options: []
    )
    context.restoreGState()

    // 6. 底部控制甲板（Deck Dock 玻璃胶囊 + 3 个发光代理节点）
    let deckW: CGFloat = 560
    let deckH: CGFloat = 136
    let deckOrigin = localToCanvas(CGPoint(x: (IconSpec.side - deckW) / 2, y: 112))
    let deckRect = CGRect(x: deckOrigin.x, y: deckOrigin.y, width: deckW, height: deckH)
    let deckPath = CGPath(roundedRect: deckRect, cornerWidth: 50, cornerHeight: 50, transform: nil)

    context.saveGState()
    context.addPath(deckPath)
    context.clip()
    let deckFill = CGGradient(
        colorsSpace: CGColorSpace(name: CGColorSpace.sRGB),
        colors: [
            CGColor(red: 0.16, green: 0.21, blue: 0.36, alpha: 0.82),
            CGColor(red: 0.08, green: 0.11, blue: 0.22, alpha: 0.90),
        ] as CFArray,
        locations: [0, 1]
    )!
    context.drawLinearGradient(
        deckFill,
        start: CGPoint(x: deckRect.midX, y: deckRect.maxY),
        end: CGPoint(x: deckRect.midX, y: deckRect.minY),
        options: []
    )
    context.restoreGState()

    // Deck 玻璃高光描边
    context.addPath(deckPath)
    context.setStrokeColor(rgba((1, 1, 1), 0.22))
    context.setLineWidth(4)
    context.strokePath()

    // 3 颗代理状态灯（Codex 青 / Claude 琥珀 / 本机控制面 翡翠绿）
    let dotY = deckRect.midY
    let dotR: CGFloat = renderGlow ? 28 : 34
    let dots: [(CGFloat, (CGFloat, CGFloat, CGFloat))] = [
        (deckRect.midX - 150, IconSpec.geminiCyan),
        (deckRect.midX, IconSpec.deckAmber),
        (deckRect.midX + 150, IconSpec.deckEmerald),
    ]
    for (x, color) in dots {
        drawGlowDot(context, center: CGPoint(x: x, y: dotY), radius: dotR, color: color, glow: renderGlow)
    }

    // 7. 外框内描边
    context.addPath(path)
    context.setStrokeColor(rgba((1, 1, 1), 0.14))
    context.setLineWidth(3)
    context.strokePath()

    context.restoreGState()
    context.restoreGState()
}

func renderIcon(size: Int) -> CGImage {
    let context = iconContext(size: size)
    drawIcon(into: context, size: size)
    return context.makeImage()!
}

func writePNG(_ image: CGImage, to url: URL) throws {
    guard let destination = CGImageDestinationCreateWithURL(url as CFURL, UTType.png.identifier as CFString, 1, nil) else {
        throw NSError(domain: "AppIcon", code: 1, userInfo: [NSLocalizedDescriptionKey: "无法创建 PNG：\(url.path)"])
    }
    CGImageDestinationAddImage(destination, image, nil)
    guard CGImageDestinationFinalize(destination) else {
        throw NSError(domain: "AppIcon", code: 2, userInfo: [NSLocalizedDescriptionKey: "写入 PNG 失败：\(url.path)"])
    }
}

func runIconUtil(iconset: URL, output: URL) throws {
    let process = Process()
    process.executableURL = URL(fileURLWithPath: "/usr/bin/iconutil")
    process.arguments = ["-c", "icns", iconset.path, "-o", output.path]
    let error = Pipe()
    process.standardError = error
    process.standardOutput = Pipe()
    try process.run()
    process.waitUntilExit()
    guard process.terminationStatus == 0 else {
        let message = String(data: error.fileHandleForReading.readDataToEndOfFile(), encoding: .utf8) ?? ""
        throw NSError(domain: "AppIcon", code: 3, userInfo: [NSLocalizedDescriptionKey: "iconutil 失败：\(message)"])
    }
}

func main() throws {
    let arguments = CommandLine.arguments
    let scriptDirectory = URL(fileURLWithPath: arguments[0])
        .resolvingSymlinksInPath()
        .deletingLastPathComponent()
    let assetsDirectory = arguments.count > 1
        ? URL(fileURLWithPath: arguments[1], isDirectory: true)
        : scriptDirectory.appending(path: "assets")
    let iconsetDirectory = assetsDirectory.appending(path: "AppIcon.iconset")

    let manager = FileManager.default
    try manager.createDirectory(at: iconsetDirectory, withIntermediateDirectories: true)

    let master = renderIcon(size: 1024)
    try writePNG(master, to: assetsDirectory.appending(path: "AppIcon-1024.png"))

    let entries: [(name: String, points: Int, scale: Int)] = [
        ("icon_16x16", 16, 1), ("icon_16x16@2x", 16, 2),
        ("icon_32x32", 32, 1), ("icon_32x32@2x", 32, 2),
        ("icon_128x128", 128, 1), ("icon_128x128@2x", 128, 2),
        ("icon_256x256", 256, 1), ("icon_256x256@2x", 256, 2),
        ("icon_512x512", 512, 1), ("icon_512x512@2x", 512, 2),
    ]
    for entry in entries {
        let pixels = entry.points * entry.scale
        try writePNG(renderIcon(size: pixels), to: iconsetDirectory.appending(path: "\(entry.name).png"))
    }

    let icns = assetsDirectory.appending(path: "AppIcon.icns")
    try? manager.removeItem(at: icns)
    try runIconUtil(iconset: iconsetDirectory, output: icns)
    try? manager.removeItem(at: iconsetDirectory)

    print("已生成 \(assetsDirectory.appending(path: "AppIcon-1024.png").path)")
    print("已生成 \(icns.path)")
}

try main()
