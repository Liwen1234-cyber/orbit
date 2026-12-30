import AppKit
import Foundation

guard CommandLine.arguments.count == 3 else {
    fputs("usage: make-icon.swift INPUT.png OUTPUT.png\n", stderr)
    exit(2)
}
let input = URL(fileURLWithPath: CommandLine.arguments[1])
let output = URL(fileURLWithPath: CommandLine.arguments[2])
guard let source = NSImage(contentsOf: input), source.size.width > 0, source.size.height > 0 else {
    fputs("could not read source icon: \(input.path)\n", stderr)
    exit(1)
}

let canvasSize = NSSize(width: 1024, height: 1024)
let canvas = NSImage(size: canvasSize)
canvas.lockFocus()
NSColor.clear.setFill()
NSRect(origin: .zero, size: canvasSize).fill()
let scale = min(canvasSize.width / source.size.width, canvasSize.height / source.size.height) * 0.88
let size = NSSize(width: source.size.width * scale, height: source.size.height * scale)
let rect = NSRect(x: (canvasSize.width - size.width) / 2,
                   y: (canvasSize.height - size.height) / 2,
                   width: size.width,
                   height: size.height)
source.draw(in: rect, from: .zero, operation: .sourceOver, fraction: 1)
canvas.unlockFocus()

guard let tiff = canvas.tiffRepresentation,
      let bitmap = NSBitmapImageRep(data: tiff),
      let png = bitmap.representation(using: .png, properties: [:]) else {
    fputs("could not render app icon\n", stderr)
    exit(1)
}
try png.write(to: output, options: .atomic)
