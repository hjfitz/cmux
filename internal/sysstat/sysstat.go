// Package sysstat samples CPU and memory for instance process trees by
// scanning /proc. Instances are session leaders (the PTY spawn setsids), so
// a tree is "every process whose session id is the instance pid". On systems
// without /proc it degrades to empty samples.
package sysstat

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// userHZ is the kernel's USER_HZ; fixed at 100 on every mainstream Linux.
const userHZ = 100.0

type Sample struct {
	CPUPercent float64
	RSSBytes   int64
}

type Collector struct {
	procDir   string
	pageSize  int64
	prevTicks map[int]uint64 // session id → Σ(utime+stime) at last collect
	prevAt    time.Time
}

func New() *Collector {
	return &Collector{
		procDir:   "/proc",
		pageSize:  int64(os.Getpagesize()),
		prevTicks: make(map[int]uint64),
	}
}

// Collect returns one sample per requested session id (instance pid).
func (c *Collector) Collect(sids []int) map[int]Sample {
	out := make(map[int]Sample, len(sids))
	want := make(map[int]bool, len(sids))
	for _, sid := range sids {
		want[sid] = true
		out[sid] = Sample{}
	}

	entries, err := os.ReadDir(c.procDir)
	if err != nil {
		return out
	}
	now := time.Now()
	elapsed := now.Sub(c.prevAt).Seconds()

	ticks := make(map[int]uint64, len(sids))
	rss := make(map[int]int64, len(sids))
	for _, e := range entries {
		pid := e.Name()
		if pid[0] < '0' || pid[0] > '9' {
			continue
		}
		raw, err := os.ReadFile(c.procDir + "/" + pid + "/stat")
		if err != nil {
			continue
		}
		sid, t, pages, ok := parseStat(string(raw))
		if !ok || !want[sid] {
			continue
		}
		ticks[sid] += t
		rss[sid] += pages * c.pageSize
	}

	for sid := range want {
		s := Sample{RSSBytes: rss[sid]}
		if prev, ok := c.prevTicks[sid]; ok && elapsed > 0 && ticks[sid] >= prev {
			s.CPUPercent = float64(ticks[sid]-prev) / userHZ / elapsed * 100
		}
		out[sid] = s
	}
	c.prevTicks = ticks
	c.prevAt = now
	return out
}

// parseStat extracts (session, utime+stime, rss pages) from a
// /proc/<pid>/stat line. Fields are counted after the last ')' because the
// comm field may contain spaces and parentheses.
func parseStat(stat string) (sid int, ticks uint64, rssPages int64, ok bool) {
	end := strings.LastIndexByte(stat, ')')
	if end < 0 || end+2 > len(stat) {
		return 0, 0, 0, false
	}
	rest := strings.Fields(stat[end+1:])
	// rest[0] is field 3 (state): session=6→rest[3], utime=14→rest[11],
	// stime=15→rest[12], rss=24→rest[21].
	if len(rest) < 22 {
		return 0, 0, 0, false
	}
	sid, err := strconv.Atoi(rest[3])
	if err != nil {
		return 0, 0, 0, false
	}
	ut, err1 := strconv.ParseUint(rest[11], 10, 64)
	st, err2 := strconv.ParseUint(rest[12], 10, 64)
	pages, err3 := strconv.ParseInt(rest[21], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, false
	}
	return sid, ut + st, pages, true
}
