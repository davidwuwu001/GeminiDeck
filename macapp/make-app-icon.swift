// 运行：swift macapp/make-app-icon.swift
// 生成 macapp/assets/AppIcon-1024.png 与 macapp/assets/AppIcon.icns。
// 所有绘制均为矢量重绘，保证小尺寸下线条与节点仍有足够视觉重量。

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

    static let cyan = (CGFloat(0.31), CGFloat(0.85), CGFloat(0.92))    // #4FD8EB
    static let teal = (CGFloat(0.22), CGFloat(0.82), CGFloat(0.77))    // #39D0C4
    static let amber = (CGFloat(1.0), CGFloat(0.71), CGFloat(0.33))    // #FFB454

    struct Node {
        let point: CGPoint
        let radius: CGFloat
        let color: (CGFloat, CGFloat, CGFloat)
        let brightness: CGFloat
    }

    // 节点以左下角为原点的局部坐标（边长 side）定义，构成抽象的「A」形星座。
    static let nodes: [Node] = [
        Node(point: CGPoint(x: 430, y: 610), radius: 80, color: amber, brightness: 1.0),   // 调度中枢
        Node(point: CGPoint(x: 314, y: 385), radius: 56, color: cyan, brightness: 0.9),    // 横杆左
        Node(point: CGPoint(x: 546, y: 385), radius: 56, color: teal, brightness: 0.9),    // 横杆右
        Node(point: CGPoint(x: 205, y: 168), radius: 62, color: cyan, brightness: 0.95),   // 左脚
        Node(point: CGPoint(x: 655, y: 168), radius: 62, color: teal, brightness: 0.95),   // 右脚
        Node(point: CGPoint(x: 250, y: 555), radius: 36, color: cyan, brightness: 0.7),    // 卫星节点
    ]

    static let edges: [(Int, Int)] = [
        (0, 1), (0, 2), (1, 2), (1, 3), (2, 4), (5, 0), (5, 1),
    ]

    static let edgeWidth: CGFloat = 26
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

// 固定种子的轻噪点，让深色渐变不显得“塑料”，同时保证脚本可复跑得到相同产物。
private func noiseImage() -> CGImage {
    let size = 256
    var generator = XorShift(state: IconSpec.noiseSeed)
    var pixels = [UInt8](repeating: 0, count: size * size * 4)
    for index in 0..<(size * size) {
        let value = UInt8(generator.next() % 256)
        let alpha = UInt8(generator.next() % 20)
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

private func drawNode(_ context: CGContext, node: IconSpec.Node, scale: CGFloat, glow enabled: Bool) {
    let center = localToCanvas(node.point)
    let radius = node.radius
    let color = node.color

    // 柔和外发光（外层已裁剪到 squircle，发光不会溢出到透明边距）
    if enabled {
        let glowRadius = radius * 2.8
        context.saveGState()
        context.addEllipse(in: CGRect(x: center.x - glowRadius, y: center.y - glowRadius, width: glowRadius * 2, height: glowRadius * 2))
        context.clip()
        let glow = CGGradient(
            colorsSpace: CGColorSpace(name: CGColorSpace.sRGB),
            colors: [rgba(color, 0.55 * node.brightness), rgba(color, 0.0)] as CFArray,
            locations: [0, 1]
        )!
        context.drawRadialGradient(
            glow,
            startCenter: center,
            startRadius: radius * 0.4,
            endCenter: center,
            endRadius: glowRadius,
            options: []
        )
        context.restoreGState()
    }

    // 节点本体：中心提亮，边缘落回主色
    let body = CGRect(x: center.x - radius, y: center.y - radius, width: radius * 2, height: radius * 2)
    let bodyGradient = CGGradient(
        colorsSpace: CGColorSpace(name: CGColorSpace.sRGB),
        colors: [
            rgba(mixed(color, (1, 1, 1), 0.55), 1),
            rgba(color, 1),
            rgba(mixed(color, (0.05, 0.08, 0.16), 0.25), 1),
        ] as CFArray,
        locations: [0, 0.62, 1]
    )!
    context.saveGState()
    context.addEllipse(in: body)
    context.clip()
    context.drawRadialGradient(
        bodyGradient,
        startCenter: CGPoint(x: center.x - radius * 0.3, y: center.y + radius * 0.3),
        startRadius: 0,
        endCenter: center,
        endRadius: radius * 1.15,
        options: []
    )
    context.restoreGState()

    // 高光
    let highlight = CGRect(
        x: center.x - radius * 0.38,
        y: center.y + radius * 0.12,
        width: radius * 0.56,
        height: radius * 0.36
    )
    context.saveGState()
    context.addEllipse(in: body)
    context.clip()
    context.addEllipse(in: highlight)
    context.setFillColor(rgba((1, 1, 1), 0.28))
    context.fillPath()
    context.restoreGState()
}

func drawIcon(into context: CGContext, size: Int) {
    let scale = CGFloat(size) / IconSpec.canvas
    // 小尺寸关闭发光并加粗结构，避免缩放后线条和节点糊成一团
    let renderGlow = size >= 128
    let edgeWidth = renderGlow ? IconSpec.edgeWidth : IconSpec.edgeWidth * 1.35
    context.saveGState()
    context.scaleBy(x: scale, y: scale)

    let path = squirclePath()

    // 深空渐变背景
    context.saveGState()
    context.addPath(path)
    context.clip()
    let background = CGGradient(
        colorsSpace: CGColorSpace(name: CGColorSpace.sRGB),
        colors: [
            CGColor(red: 0.063, green: 0.102, blue: 0.188, alpha: 1),   // #101A30
            CGColor(red: 0.039, green: 0.059, blue: 0.118, alpha: 1),   // #0A0F1E
        ] as CFArray,
        locations: [0, 1]
    )!
    context.drawLinearGradient(
        background,
        start: CGPoint(x: IconSpec.inset, y: IconSpec.inset + IconSpec.side),
        end: CGPoint(x: IconSpec.inset + IconSpec.side, y: IconSpec.inset),
        options: []
    )

    // 以调度中枢为中心的径向光晕（强度克制，避免盖过网格）
    let haloCenter = localToCanvas(IconSpec.nodes[0].point)
    let halo = CGGradient(
        colorsSpace: CGColorSpace(name: CGColorSpace.sRGB),
        colors: [
            rgba(IconSpec.cyan, 0.13),
            rgba(IconSpec.teal, 0.05),
            rgba(IconSpec.teal, 0.0),
        ] as CFArray,
        locations: [0, 0.5, 1]
    )!
    context.drawRadialGradient(
        halo,
        startCenter: haloCenter,
        startRadius: 0,
        endCenter: haloCenter,
        endRadius: IconSpec.side * 0.85,
        options: []
    )

    // 顶部柔光
    let topLight = CGGradient(
        colorsSpace: CGColorSpace(name: CGColorSpace.sRGB),
        colors: [rgba((1, 1, 1), 0.07), rgba((1, 1, 1), 0.0)] as CFArray,
        locations: [0, 1]
    )!
    context.drawLinearGradient(
        topLight,
        start: CGPoint(x: 0, y: IconSpec.inset + IconSpec.side),
        end: CGPoint(x: 0, y: IconSpec.inset + IconSpec.side * 0.45),
        options: []
    )

    // 轻噪点
    let noise = noiseImage()
    context.draw(noise, in: CGRect(x: 0, y: 0, width: IconSpec.canvas, height: IconSpec.canvas))

    // 内描边：顶部亮、底部暗，增加体积感
    context.addPath(path)
    context.setStrokeColor(rgba((1, 1, 1), 0.12))
    context.setLineWidth(3)
    context.strokePath()

    context.restoreGState()

    // 连线：先铺一层宽而淡的光晕，再画半透明主线
    let edgeColor = mixed(IconSpec.cyan, IconSpec.teal, 0.5)
    context.saveGState()
    context.setLineCap(.round)
    context.setLineJoin(.round)
    context.addPath(path)
    context.clip()

    func strokeEdges(width: CGFloat, alpha: CGFloat, shadowBlur: CGFloat, shadowAlpha: CGFloat) {
        context.saveGState()
        context.setShadow(offset: .zero, blur: shadowBlur * scale, color: rgba(edgeColor, shadowAlpha))
        context.setStrokeColor(rgba(edgeColor, alpha))
        context.setLineWidth(width)
        for (from, to) in IconSpec.edges {
            let start = localToCanvas(IconSpec.nodes[from].point)
            let end = localToCanvas(IconSpec.nodes[to].point)
            context.move(to: start)
            context.addLine(to: end)
        }
        context.strokePath()
        context.restoreGState()
    }

    if renderGlow {
        strokeEdges(width: IconSpec.edgeWidth * 2.6, alpha: 0.10, shadowBlur: 48, shadowAlpha: 0.0)
    }
    strokeEdges(width: edgeWidth, alpha: renderGlow ? 0.78 : 0.95, shadowBlur: 36, shadowAlpha: renderGlow ? 0.55 : 0.0)
    context.restoreGState()

    // 中枢节点外环
    let hub = IconSpec.nodes[0]
    let hubCenter = localToCanvas(hub.point)
    context.saveGState()
    context.addPath(path)
    context.clip()
    if renderGlow {
        context.setStrokeColor(rgba(IconSpec.amber, 0.35))
        context.setLineWidth(7)
    } else {
        context.setStrokeColor(rgba(IconSpec.amber, 0.55))
        context.setLineWidth(14)
    }
    context.addEllipse(in: CGRect(
        x: hubCenter.x - hub.radius - 22,
        y: hubCenter.y - hub.radius - 22,
        width: (hub.radius + 22) * 2,
        height: (hub.radius + 22) * 2
    ))
    context.strokePath()
    context.restoreGState()

    // 卫星节点先画，再画主要节点，保证前景层次；发光裁剪到 squircle 内
    context.saveGState()
    context.addPath(path)
    context.clip()
    for index in [5, 3, 4, 1, 2, 0] {
        drawNode(context, node: IconSpec.nodes[index], scale: scale, glow: renderGlow)
    }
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
