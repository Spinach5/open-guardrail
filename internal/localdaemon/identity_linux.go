package localdaemon

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func nativeProcessStart(pid int) string {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return ""
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return linuxStartIdentity(string(data), string(boot))
}

func linuxStartIdentity(stat, boot string) string {
	// comm (field 2) can contain spaces and closing parentheses. The last
	// closing parenthesis is followed by field 3; starttime is field 22.
	end := strings.LastIndexByte(stat, ')')
	if end < 0 {
		return ""
	}
	fields := strings.Fields(stat[end+1:])
	boot = strings.TrimSpace(boot)
	if len(fields) < 20 || len(strings.Fields(boot)) != 1 {
		return ""
	}
	start, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil || start == 0 {
		return ""
	}
	return "proc:" + boot + ":" + strconv.FormatUint(start, 10)
}
