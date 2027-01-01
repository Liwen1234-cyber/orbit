import Foundation

// Display model for one client connection matched by the running mihomo core.
// Actual logfmt parsing and file tailing live once in Go's `internal/connlog`
// package (invoked via EngineBridge.tailConnectionLog) so Windows, macOS, and
// Linux share the exact same parser.
enum ConnLogKind: Int {
    case direct = 1
    case proxy
    case reject
}

struct ConnLogEntry: Identifiable, Equatable {
    let id = UUID()
    let at: Date
    let network: String
    let destination: String
    let rule: String
    let outbound: String
    let kind: ConnLogKind

    var routeTag: String {
        switch kind {
        case .direct: return "DIRECT"
        case .proxy: return "PROXY"
        case .reject: return "REJECT"
        }
    }

    var detailText: String {
        var out = destination
        if kind == .proxy && !outbound.isEmpty {
            out += "  →  " + outbound
        }
        if !rule.isEmpty {
            out += "  ·  " + rule
        }
        if !network.isEmpty {
            out = network + "  " + out
        }
        return out
    }

    var displayLine: String { "[\(routeTag)] \(detailText)" }

    // Clipboard rows keep the time column that the on-screen view shows
    // beside the badge; displayLine is also what search matches against.
    var copyLine: String { "\(timeText) \(displayLine)" }

    var timeText: String { ConnLogEntry.timeFormatter.string(from: at) }

    private static let timeFormatter: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "HH:mm:ss"
        return f
    }()
}
