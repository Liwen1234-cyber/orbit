package main

import (
	"strings"
	"time"
)

// connLogKind is the user-facing disposition of a proxied connection: sent
// straight out, carried by a proxy outbound, or rejected by a rule.
type connLogKind int

const (
	connDirect connLogKind = iota + 1
	connProxy
	connReject
)

// connLogEntry is one client connection matched by the running mihomo core.
// Mihomo writes a line at info level as soon as a connection is matched:
//
//	[TCP] 127.0.0.1:58371 --> example.com:443 match GeoSite(cn) using DIRECT
//
// The parser keeps the destination, the matched rule and the outbound so the
// GUIs can show "direct / proxy / reject" without exposing mihomo's raw logfmt.
type connLogEntry struct {
	At          time.Time
	Network     string
	Source      string
	Destination string
	Rule        string
	Outbound    string
	Kind        connLogKind
}

// parseConnLog parses one mihomo log line. It returns false for every other
// line (startup notices, DNS chatter, dial-error warnings) and for the core's
// own internal dials (`mihomo --> ...`), which are health checks and DoH, not
// website traffic the user asked to see.
func parseConnLog(line string) (connLogEntry, bool) {
	if logfmtValue(line, "level") != "info" {
		return connLogEntry{}, false
	}
	msg := logfmtValue(line, "msg")
	var e connLogEntry
	switch {
	case strings.HasPrefix(msg, "[TCP] "):
		e.Network = "TCP"
		msg = strings.TrimPrefix(msg, "[TCP] ")
	case strings.HasPrefix(msg, "[UDP] "):
		e.Network = "UDP"
		msg = strings.TrimPrefix(msg, "[UDP] ")
	default:
		return connLogEntry{}, false
	}
	arrow := strings.Index(msg, " --> ")
	if arrow <= 0 {
		return connLogEntry{}, false
	}
	e.Source = strings.TrimSpace(msg[:arrow])
	if e.Source == "mihomo" {
		return connLogEntry{}, false
	}
	rest := msg[arrow+len(" --> "):]
	// Split at the " using " that ends the rule clause, not at the last one:
	// an outbound name from a subscription can itself contain " using " (and
	// spaces inside brackets, e.g. `SUB-EXIT[OpenVPN Exit]`).
	if i := strings.Index(rest, " doesn't match any rule"); i >= 0 {
		e.Destination = strings.TrimSpace(rest[:i])
		after := rest[i+len(" doesn't match any rule"):]
		if !strings.HasPrefix(after, " using ") {
			return connLogEntry{}, false
		}
		e.Rule = ""
		e.Outbound = strings.TrimSpace(after[len(" using "):])
	} else if i := strings.Index(rest, " match "); i >= 0 {
		e.Destination = strings.TrimSpace(rest[:i])
		after := rest[i+len(" match "):]
		j := strings.Index(after, " using ")
		if j < 0 {
			return connLogEntry{}, false
		}
		e.Rule = strings.TrimSpace(after[:j])
		e.Outbound = strings.TrimSpace(after[j+len(" using "):])
	} else {
		// mihomo in `mode: direct` logs the shape without a rule clause:
		// `[TCP] 127.0.0.1:62051 --> example.com:80 using DIRECT`.
		j := strings.Index(rest, " using ")
		if j < 0 {
			return connLogEntry{}, false
		}
		e.Destination = strings.TrimSpace(rest[:j])
		e.Rule = ""
		e.Outbound = strings.TrimSpace(rest[j+len(" using "):])
	}
	if e.Outbound == "" || e.Destination == "" {
		return connLogEntry{}, false
	}
	switch {
	case e.Outbound == "DIRECT":
		e.Kind = connDirect
	case e.Outbound == "REJECT" || strings.HasPrefix(e.Outbound, "REJECT-"):
		e.Kind = connReject
	default:
		e.Kind = connProxy
	}
	e.At = time.Now()
	if raw := logfmtValue(line, "time"); raw != "" {
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			e.At = t
		}
	}
	return e, true
}

// targetText is the language-neutral part of a connection row: protocol,
// destination, the proxy outbound when one was used, and the matched rule.
func (e connLogEntry) targetText() string {
	out := e.Destination
	if e.Kind == connProxy && e.Outbound != "" {
		out += "  →  " + e.Outbound
	}
	if e.Rule != "" {
		out += "  ·  " + e.Rule
	}
	if e.Network != "" {
		out = e.Network + "  " + out
	}
	return out
}

// logfmtValue extracts a key=value field from a logrus text line. Quoted
// values are unescaped; bare values end at the next space.
func logfmtValue(line, key string) string {
	needle := key + "="
	for pos := 0; pos < len(line); {
		i := strings.Index(line[pos:], needle)
		if i < 0 {
			return ""
		}
		i += pos
		if i == 0 || line[i-1] == ' ' {
			rest := line[i+len(needle):]
			if len(rest) == 0 {
				return ""
			}
			if rest[0] != '"' {
				if j := strings.IndexByte(rest, ' '); j >= 0 {
					return rest[:j]
				}
				return rest
			}
			var b strings.Builder
			for j := 1; j < len(rest); j++ {
				c := rest[j]
				if c == '\\' && j+1 < len(rest) {
					j++
					switch rest[j] {
					case 'n':
						b.WriteByte('\n')
					case 't':
						b.WriteByte('\t')
					case '"':
						b.WriteByte('"')
					case '\\':
						b.WriteByte('\\')
					default:
						b.WriteByte(rest[j])
					}
					continue
				}
				if c == '"' {
					return b.String()
				}
				b.WriteByte(c)
			}
			return b.String()
		}
		pos = i + len(needle)
	}
	return ""
}
