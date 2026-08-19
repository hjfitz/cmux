package registry

import (
	"os"
	"strings"
)

// procStartMatches compares a record's procStart against the process's real
// start time — field 22 of /proc/<pid>/stat, the same pid-reuse guard Claude
// Code itself uses. Where /proc is unavailable (non-Linux), it accepts the
// record: the freshness window still bounds staleness.
func procStartMatches(pid int, procStart string) bool {
	raw, err := os.ReadFile("/proc/" + itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	got, ok := procStatStartTime(string(raw))
	if !ok {
		return true
	}
	return got == procStart
}

// procStatStartTime extracts field 22 (starttime). The comm field (2) may
// contain spaces and parentheses, so fields are counted after the last ')'.
func procStatStartTime(stat string) (string, bool) {
	end := strings.LastIndexByte(stat, ')')
	if end < 0 || end+2 > len(stat) {
		return "", false
	}
	rest := strings.Fields(stat[end+1:])
	// rest[0] is field 3 (state); starttime is field 22 → index 19.
	if len(rest) < 20 {
		return "", false
	}
	return rest[19], true
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
