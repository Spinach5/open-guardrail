//go:build !linux

package localdaemon

func nativeProcessStart(_ int) string { return "" }
