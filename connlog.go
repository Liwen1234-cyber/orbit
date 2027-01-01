package main

import (
	"github.com/xhwarp/warp-client/internal/connlog"
)

// Thin aliases over internal/connlog so existing root-package callers (Windows
// GUI and connlog_test.go) share the exact same implementation as macOS/Linux.
type connLogKind = connlog.Kind

const (
	connDirect = connlog.Direct
	connProxy  = connlog.Proxy
	connReject = connlog.Reject
)

type connLogEntry = connlog.Entry

func parseConnLog(line string) (connLogEntry, bool) {
	return connlog.Parse(line)
}

func connLogTargetText(e connLogEntry) string {
	return e.TargetText()
}
