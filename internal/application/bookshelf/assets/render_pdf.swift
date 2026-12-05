import AppKit
import PDFKit
import Foundation

let args = CommandLine.arguments
guard args.count == 3 else { fputs("usage: render_pdf input.pdf output_dir\n", stderr); exit(2) }
let input = URL(fileURLWithPath: args[1])
let output = URL(fileURLWithPath: args[2], isDirectory: true)
guard let document = PDFDocument(url: input) else { fputs("cannot open PDF\n", stderr); exit(3) }
guard document.pageCount > 0 && document.pageCount <= 5000 else { fputs("invalid PDF page count\n", stderr); exit(4) }
let manager = FileManager.default
try manager.createDirectory(at: output, withIntermediateDirectories: true)
for index in 0..<document.pageCount {
    guard let page = document.page(at: index) else { fputs("cannot read page\n", stderr); exit(5) }
    let bounds = page.bounds(for: .mediaBox)
    let scale = min(min(1800.0 / max(bounds.width, 1), 2400.0 / max(bounds.height, 1)), 2.0)
    let width = max(1, Int((bounds.width * scale).rounded()))
    let height = max(1, Int((bounds.height * scale).rounded()))
    let image = page.thumbnail(of: NSSize(width: width, height: height), for: .mediaBox)
    guard let tiff = image.tiffRepresentation,
          let bitmap = NSBitmapImageRep(data: tiff),
          let png = bitmap.representation(using: .png, properties: [:]) else { fputs("cannot encode page image\n", stderr); exit(6) }
    let stem = String(format: "page-%05d", index + 1)
    try png.write(to: output.appendingPathComponent(stem + ".png"), options: .atomic)
    try (page.string ?? "").write(to: output.appendingPathComponent(stem + ".txt"), atomically: true, encoding: .utf8)
}
