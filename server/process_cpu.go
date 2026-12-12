//go:build linux

package main

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"
)

// Linux USER_HZ on the supported architectures, independent of kernel CONFIG_HZ.
const processTicksPerSecond = 100

type processCPUPoint struct {
	start string
	ticks uint64
	at    time.Time
}

// Enumerate again for the second pass: exited processes disappear, and new
// processes remain visible but have no comparable CPU sample. Never read argv.
func walkProcessStats(ctx context.Context, visit func(process)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return err
	}
	up := uptime()
	for _, en := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		pid, err := strconv.Atoi(en.Name())
		if err != nil || pid <= 0 {
			continue
		}
		b, err := os.ReadFile("/proc/" + en.Name() + "/stat")
		if err != nil {
			continue
		}
		if p, err := parseStat(string(b), up); err == nil && p.PID == pid {
			visit(p)
		}
	}
	return ctx.Err()
}

func processCPUBaseline(ctx context.Context) (map[int]processCPUPoint, error) {
	points := make(map[int]processCPUPoint)
	err := walkProcessStats(ctx, func(p process) {
		// Don't retain a full /proc/PID/stat string per PID across the wait.
		points[p.PID] = processCPUPoint{strings.Clone(p.Start), p.ticks, time.Now()}
	})
	if err != nil {
		return nil, err
	}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return points, nil
	}
}

func (p *process) measureCPU(prev processCPUPoint, at time.Time) {
	// Use each PID's actual monotonic interval, not the nominal sleep. One
	// saturated core is 100%; multithreaded processes may exceed that.
	dt := at.Sub(prev.at)
	if prev.at.IsZero() || prev.start != p.Start || p.ticks < prev.ticks || dt < time.Second {
		return
	}
	percent := 100 * float64(p.ticks-prev.ticks) / processTicksPerSecond / dt.Seconds()
	p.RecentCPU = &percent
	p.IntervalMS = dt.Milliseconds()
}
