import AppKit

let width = 720, height = 440
let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: width * 2, pixelsHigh: height * 2,
    bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
    colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
NSGraphicsContext.saveGraphicsState()
NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: bitmap)
NSGraphicsContext.current!.cgContext.scaleBy(x: 2, y: 2)
NSColor.white.setFill()
NSRect(x: 0, y: 0, width: width, height: height).fill()
for (x, color) in [(195.0, NSColor.systemRed), (525.0, NSColor.systemBlue)] {
    let gradient = NSGradient(colors: [color.withAlphaComponent(0.13), color.withAlphaComponent(0)])!
    gradient.draw(fromCenter: NSPoint(x: x, y: 230), radius: 0,
                  toCenter: NSPoint(x: x, y: 230), radius: 145, options: [])
}
func centered(_ text: String, y: CGFloat, size: CGFloat, color: NSColor, weight: NSFont.Weight = .regular) {
    let attributes: [NSAttributedString.Key: Any] = [.font: NSFont.systemFont(ofSize: size, weight: weight), .foregroundColor: color]
    let string = NSAttributedString(string: text, attributes: attributes)
    string.draw(at: NSPoint(x: (CGFloat(width) - string.size().width) / 2, y: y))
}
centered("NYIST Connect", y: 365, size: 25, color: NSColor(calibratedWhite: 0.17, alpha: 1), weight: .semibold)
centered("CIPS@NYIST", y: 336, size: 13, color: NSColor(calibratedWhite: 0.5, alpha: 1))
let arrow = NSBezierPath()
arrow.move(to: NSPoint(x: 351, y: 245)); arrow.line(to: NSPoint(x: 367, y: 230)); arrow.line(to: NSPoint(x: 351, y: 215))
arrow.lineWidth = 5; arrow.lineCapStyle = .round; arrow.lineJoinStyle = .round
NSColor(calibratedWhite: 0.4, alpha: 1).setStroke(); arrow.stroke()
centered("将左侧应用拖入 Applications 即可安装", y: 67, size: 15, color: NSColor(calibratedWhite: 0.38, alpha: 1))
centered("安装后，请从“应用程序”中打开", y: 40, size: 12, color: NSColor(calibratedWhite: 0.56, alpha: 1))
NSGraphicsContext.restoreGraphicsState()
bitmap.size = NSSize(width: width, height: height)
try bitmap.representation(using: .png, properties: [:])!.write(to: URL(fileURLWithPath: CommandLine.arguments[1]))
