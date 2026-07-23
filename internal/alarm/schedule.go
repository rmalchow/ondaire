// Package alarm implements per-room scheduled playback (D-alarm): a small
// wall-clock scheduler that, at a configured day-of-week + time, joins speakers,
// sets volume, and plays a stream or a folder-of-files "playlist" on the room it
// targets. The schedule math here is pure (no I/O, no wall clock of its own) so
// it can be shared by the cluster snapshot projection and unit-tested directly.
package alarm

import (
	"strings"
	"time"

	"ondaire/internal/contracts"
)

// dayAbbrev is indexed by time.Weekday (0=Sunday..6=Saturday).
var dayAbbrev = [7]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// DueAt reports whether an alarm should fire at wall-clock time t: its weekday is
// selected and the hour+minute match. Second/nanosecond are ignored — firing is
// gated to the minute by the caller's dedup.
func DueAt(spec contracts.AlarmSpec, t time.Time) bool {
	wd := int(t.Weekday())
	return spec.Days[wd] && t.Hour() == spec.Hour && t.Minute() == spec.Min
}

// NextExecution returns the first wall-clock instant strictly after `from` on
// which the alarm fires, or the zero Time when no day is selected. It scans up to
// eight days ahead (one full week plus today) in the location of `from`.
func NextExecution(spec contracts.AlarmSpec, from time.Time) time.Time {
	if !anyDay(spec) || spec.Hour < 0 || spec.Hour > 23 || spec.Min < 0 || spec.Min > 59 {
		return time.Time{}
	}
	loc := from.Location()
	base := time.Date(from.Year(), from.Month(), from.Day(), spec.Hour, spec.Min, 0, 0, loc)
	for offset := 0; offset <= 7; offset++ {
		cand := base.AddDate(0, 0, offset)
		if !cand.After(from) {
			continue
		}
		if spec.Days[int(cand.Weekday())] {
			return cand
		}
	}
	return time.Time{}
}

// Label renders a compact human schedule: "daily 16:00", "mon,tue,fri 16:00", or
// "never" when no day is selected. Days are listed Monday-first for readability.
func Label(spec contracts.AlarmSpec) string {
	hm := clockLabel(spec.Hour, spec.Min)
	if allDays(spec) {
		return "daily " + hm
	}
	// Monday-first order (mon..sun) reads more naturally than Sunday-first.
	order := []int{1, 2, 3, 4, 5, 6, 0}
	var days []string
	for _, wd := range order {
		if spec.Days[wd] {
			days = append(days, dayAbbrev[wd])
		}
	}
	if len(days) == 0 {
		return "never"
	}
	return strings.Join(days, ",") + " " + hm
}

func clockLabel(h, m int) string {
	return two(h) + ":" + two(m)
}

func two(n int) string {
	if n < 0 {
		n = 0
	}
	if n < 10 {
		return "0" + itoa(n)
	}
	return itoa(n)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [3]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func anyDay(spec contracts.AlarmSpec) bool {
	for _, d := range spec.Days {
		if d {
			return true
		}
	}
	return false
}

func allDays(spec contracts.AlarmSpec) bool {
	for _, d := range spec.Days {
		if !d {
			return false
		}
	}
	return true
}
