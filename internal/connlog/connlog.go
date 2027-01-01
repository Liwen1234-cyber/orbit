// Package connlog parses and tails mihomo connection logs into a single
// canonical structure shared by Windows, macOS, and Linux frontends.
package connlog

import (
	"bufio"
	"io"
	"os"
	"strings"
	"time"
)

// Kind is the user-facing disposition of a proxied connection: sent straight
// out, carried by a proxy outbound, or rejected by a rule.
type Kind int

const (
	Direct Kind = iota + 1
	Proxy
	Reject
)

// String returns the canonical uppercase route tag ("DIRECT", "PROXY", "REJECT").
func (k Kind) String() string {
	switch k {
	case Direct:
		return "DIRECT"
	case Proxy:
		return "PROXY"
	case Reject:
		return "REJECT"
	default:
		return ""
	}
}

// Entry is one client connection matched by the running mihomo core.
// JSON fields are the stable wire format consumed by desktop frontends.
type Entry struct {
	At          time.Time `json:"at"`
	Network     string    `json:"network"`
	Source      string    `json:"source,omitempty"`
	Destination string    `json:"destination"`
	Rule        string    `json:"rule"`
	Outbound    string    `json:"outbound"`
	Kind        Kind      `json:"kind"`
	RouteTag    string    `json:"route_tag"`
}

// TargetText is the language-neutral summary of a connection row: protocol,
// destination, the proxy outbound when one was used, and the matched rule.
func (e Entry) TargetText() string {
	out := e.Destination
	if e.Kind == Proxy && e.Outbound != "" {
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

// Parse parses one mihomo log line. It returns false for every other line
// (startup notices, DNS chatter, dial-error warnings) and for the core's own
// internal dials (`mihomo --> ...`).
func Parse(line string) (Entry, bool) {
	if LogfmtValue(line, "level") != "info" {
		return Entry{}, false
	}
	msg := LogfmtValue(line, "msg")
	var e Entry
	switch {
	case strings.HasPrefix(msg, "[TCP] "):
		e.Network = "TCP"
		msg = strings.TrimPrefix(msg, "[TCP] ")
	case strings.HasPrefix(msg, "[UDP] "):
		e.Network = "UDP"
		msg = strings.TrimPrefix(msg, "[UDP] ")
	default:
		return Entry{}, false
	}
	arrow := strings.Index(msg, " --> ")
	if arrow <= 0 {
		return Entry{}, false
	}
	e.Source = strings.TrimSpace(msg[:arrow])
	if e.Source == "mihomo" {
		return Entry{}, false
	}
	rest := msg[arrow+len(" --> "):]
	// Split at the " using " that ends the rule clause, not at the last one:
	// an outbound name from a subscription can itself contain " using " (and
	// spaces inside brackets, e.g. `SUB-EXIT[OpenVPN Exit]`).
	if i := strings.Index(rest, " doesn't match any rule"); i >= 0 {
		e.Destination = strings.TrimSpace(rest[:i])
		after := rest[i+len(" doesn't match any rule"):]
		if !strings.HasPrefix(after, " using ") {
			return Entry{}, false
		}
		e.Rule = ""
		e.Outbound = strings.TrimSpace(after[len(" using "):])
	} else if i := strings.Index(rest, " match "); i >= 0 {
		e.Destination = strings.TrimSpace(rest[:i])
		after := rest[i+len(" match "):]
		j := strings.Index(after, " using ")
		if j < 0 {
			return Entry{}, false
		}
		e.Rule = strings.TrimSpace(after[:j])
		e.Outbound = strings.TrimSpace(after[j+len(" using "):])
	} else {
		// mihomo in `mode: direct` logs the shape without a rule clause:
		// `[TCP] 127.0.0.1:62051 --> example.com:80 using DIRECT`.
		j := strings.Index(rest, " using ")
		if j < 0 {
			return Entry{}, false
		}
		e.Destination = strings.TrimSpace(rest[:j])
		e.Rule = ""
		e.Outbound = strings.TrimSpace(rest[j+len(" using "):])
	}
	if e.Outbound == "" || e.Destination == "" {
		return Entry{}, false
	}
	switch {
	case e.Outbound == "DIRECT":
		e.Kind = Direct
	case e.Outbound == "REJECT" || strings.HasPrefix(e.Outbound, "REJECT-"):
		e.Kind = Reject
	default:
		e.Kind = Proxy
	}
	e.RouteTag = e.Kind.String()
	e.At = time.Now()
	if raw := LogfmtValue(line, "time"); raw != "" {
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			e.At = t
		}
	}
	return e, true
}

// TailResult is the structured output of TailFile.
type TailResult struct {
	Entries    []Entry `json:"entries"`
	NextOffset int64   `json:"next_offset"`
	Truncated  bool    `json:"truncated,omitempty"`
}

// TailFile reads newly appended lines from path starting at byte offset, parses
// connection entries, and returns the updated byte offset (only advancing past
// complete newline-terminated lines). If the file shrank (e.g. core restart),
// reading automatically resets to offset 0 and sets Truncated=true.
func TailFile(path string, offset int64, maxEntries int) (TailResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return TailResult{Entries: []Entry{}, NextOffset: offset}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return TailResult{Entries: []Entry{}, NextOffset: offset}, err
	}

	res := TailResult{Entries: []Entry{}, NextOffset: offset}
	if offset < 0 || info.Size() < offset {
		offset = 0
		res.NextOffset = 0
		res.Truncated = true
	}
	if info.Size() == offset {
		return res, nil
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return res, err
	}

	reader := bufio.NewReader(f)
	curOffset := offset
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			// Only consume complete lines so a half-written log line is retried next poll.
			if strings.HasSuffix(line, "\n") {
				curOffset += int64(len(line))
				trimmed := strings.TrimRight(line, "\r\n")
				if entry, ok := Parse(trimmed); ok {
					res.Entries = append(res.Entries, entry)
				}
			} else {
				break
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return res, err
		}
	}
	res.NextOffset = curOffset
	if maxEntries > 0 && len(res.Entries) > maxEntries {
		res.Entries = res.Entries[len(res.Entries)-maxEntries:]
	}
	return res, nil
}

// LogfmtValue extracts a key=value field from a logrus text line. Quoted
// values are unescaped; bare values end at the next space.
func LogfmtValue(line, key string) string {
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
