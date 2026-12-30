//go:build !windows

package main

import "strconv"

// shortVersion is shared with the Windows About panel but also used by CLI
// diagnostics on other platforms.
func shortVersion() string {
	if version := resolveVersion(); version != "dev" {
		return "v" + version
	}
	return "dev"
}

func itoa(value int64) string { return strconv.FormatInt(value, 10) }
