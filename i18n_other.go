//go:build !windows

package main

// Off Windows the Go engine has no UI of its own: the macOS front end is the
// SwiftUI app, which carries its own localized strings. The engine's remaining
// use of tr is for node-class slot labels ("机房"/"家宽"), and Chinese is the
// source language, so identity matches what tr does for zh on Windows.
func tr(s string) string { return s }
