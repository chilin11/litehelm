//go:build linux

package main

import "sort"

func sortProcesses(ps []process, order string) {
	sort.Slice(ps, func(i, j int) bool {
		if order == "recent" {
			x, y := ps[i].RecentCPU, ps[j].RecentCPU
			if (x == nil) != (y == nil) {
				return x != nil // Unknown sorts below a measured zero.
			}
			if x != nil && *x != *y {
				return *x > *y
			}
		}
		if order == "cpu" && ps[i].CPU != ps[j].CPU {
			return ps[i].CPU > ps[j].CPU
		}
		if ps[i].Memory != ps[j].Memory {
			return ps[i].Memory > ps[j].Memory
		}
		return ps[i].PID < ps[j].PID
	})
}
