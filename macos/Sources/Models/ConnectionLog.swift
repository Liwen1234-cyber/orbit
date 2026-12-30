import Foundation

// One client connection matched by the running mihomo core, parsed from the
// core's info log (`[TCP] src --> dst match Rule using Outbound`). The website
// view uses it to show whether a connection went direct, through a proxy, or
// was rejected, without exposing mihomo's raw logfmt lines.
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

enum ConnectionLogParser {
    static func parse(_ line: String, fallback: Date = Date()) -> ConnLogEntry? {
        guard logfmtValue(line, "level") == "info",
              let rawMsg = logfmtValue(line, "msg") else { return nil }
        var msg = rawMsg
        let network: String
        if msg.hasPrefix("[TCP] ") {
            network = "TCP"
            msg.removeFirst(6)
        } else if msg.hasPrefix("[UDP] ") {
            network = "UDP"
            msg.removeFirst(6)
        } else {
            return nil
        }
        guard let arrow = msg.range(of: " --> ") else { return nil }
        let source = msg[..<arrow.lowerBound].trimmingCharacters(in: .whitespacesAndNewlines)
        guard !source.isEmpty, source != "mihomo" else { return nil }
        let rest = String(msg[arrow.upperBound...])
        // Split at the " using " that ends the rule clause, not at the last
        // one: an outbound name can itself contain " using ".
        let destination: String
        let rule: String
        let outbound: String
        if let noRule = rest.range(of: " doesn't match any rule") {
            destination = rest[..<noRule.lowerBound].trimmingCharacters(in: .whitespacesAndNewlines)
            let after = rest[noRule.upperBound...]
            guard after.hasPrefix(" using ") else { return nil }
            rule = ""
            outbound = String(after.dropFirst(" using ".count)).trimmingCharacters(in: .whitespacesAndNewlines)
        } else if let match = rest.range(of: " match ") {
            destination = rest[..<match.lowerBound].trimmingCharacters(in: .whitespacesAndNewlines)
            let after = rest[match.upperBound...]
            guard let using = after.range(of: " using ") else { return nil }
            rule = after[..<using.lowerBound].trimmingCharacters(in: .whitespacesAndNewlines)
            outbound = after[using.upperBound...].trimmingCharacters(in: .whitespacesAndNewlines)
        } else {
            // mihomo in `mode: direct` logs the shape without a rule clause:
            // `[TCP] 127.0.0.1:62051 --> example.com:80 using DIRECT`.
            guard let using = rest.range(of: " using ") else { return nil }
            destination = rest[..<using.lowerBound].trimmingCharacters(in: .whitespacesAndNewlines)
            rule = ""
            outbound = rest[using.upperBound...].trimmingCharacters(in: .whitespacesAndNewlines)
        }
        guard !destination.isEmpty, !outbound.isEmpty else { return nil }
        let kind: ConnLogKind
        if outbound == "DIRECT" {
            kind = .direct
        } else if outbound == "REJECT" || outbound.hasPrefix("REJECT-") {
            kind = .reject
        } else {
            kind = .proxy
        }
        let at = logfmtValue(line, "time").flatMap(parseTime) ?? fallback
        return ConnLogEntry(
            at: at,
            network: network,
            destination: destination,
            rule: rule,
            outbound: outbound,
            kind: kind
        )
    }

    private static let isoFractional: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f
    }()

    private static let isoPlain: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime]
        return f
    }()

    private static func parseTime(_ raw: String) -> Date? {
        isoFractional.date(from: raw) ?? isoPlain.date(from: raw)
    }

    // logfmtValue extracts a key=value field from a logrus text line. Quoted
    // values are unescaped; bare values end at the next space.
    private static func logfmtValue(_ line: String, _ key: String) -> String? {
        let needle = key + "="
        var searchStart = line.startIndex
        while let range = line.range(of: needle, range: searchStart..<line.endIndex) {
            let validStart = range.lowerBound == line.startIndex
                || line[line.index(before: range.lowerBound)] == " "
            if validStart {
                let rest = line[range.upperBound...]
                guard let first = rest.first else { return nil }
                if first != "\"" {
                    if let space = rest.firstIndex(of: " ") { return String(rest[..<space]) }
                    return String(rest)
                }
                var out = ""
                var i = rest.index(after: rest.startIndex)
                while i < rest.endIndex {
                    let c = rest[i]
                    if c == "\\" {
                        let next = rest.index(after: i)
                        if next < rest.endIndex {
                            switch rest[next] {
                            case "n": out.append("\n")
                            case "t": out.append("\t")
                            case "\"": out.append("\"")
                            case "\\": out.append("\\")
                            default: out.append(rest[next])
                            }
                            i = rest.index(after: next)
                            continue
                        }
                    }
                    if c == "\"" { return out }
                    out.append(c)
                    i = rest.index(after: i)
                }
                return out
            }
            searchStart = range.upperBound
        }
        return nil
    }
}
