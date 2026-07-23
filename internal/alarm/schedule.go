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

// dateLayout is the local calendar-date format one-off alarms store in Date.
const dateLayout = "2006-01-02"

// dated reports whether the alarm is pinned to a specific calendar date.
func dated(spec contracts.AlarmSpec) bool {
	return strings.TrimSpace(spec.Date) != ""
}

// specLoc resolves the alarm's timezone: its IANA Tz when set and loadable, else
// fallback (the caller's location — normally server-local). Embedded tzdata means
// LoadLocation works even on images without a system zoneinfo (see cmd/ondaire).
func specLoc(spec contracts.AlarmSpec, fallback *time.Location) *time.Location {
	if tz := strings.TrimSpace(spec.Tz); tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	return fallback
}

// DueAt reports whether an alarm should fire at instant t. t is converted into the
// alarm's own timezone, then the wall-clock hour+minute must match; a date-pinned
// alarm additionally needs that date, a weekly alarm needs that weekday. Firing is
// gated to the minute by the caller's dedup.
func DueAt(spec contracts.AlarmSpec, t time.Time) bool {
	lt := t.In(specLoc(spec, t.Location()))
	if lt.Hour() != spec.Hour || lt.Minute() != spec.Min {
		return false
	}
	if dated(spec) {
		d, err := time.ParseInLocation(dateLayout, strings.TrimSpace(spec.Date), lt.Location())
		if err != nil {
			return false
		}
		return d.Year() == lt.Year() && d.YearDay() == lt.YearDay()
	}
	return spec.Days[int(lt.Weekday())]
}

// NextExecution returns the first wall-clock instant strictly after `from` on
// which the alarm fires, or the zero Time when it never will (no day selected, a
// past one-off date, or an out-of-range time). It works in the location of `from`.
func NextExecution(spec contracts.AlarmSpec, from time.Time) time.Time {
	if spec.Hour < 0 || spec.Hour > 23 || spec.Min < 0 || spec.Min > 59 {
		return time.Time{}
	}
	loc := specLoc(spec, from.Location())
	if dated(spec) {
		d, err := time.ParseInLocation(dateLayout, strings.TrimSpace(spec.Date), loc)
		if err != nil {
			return time.Time{}
		}
		cand := time.Date(d.Year(), d.Month(), d.Day(), spec.Hour, spec.Min, 0, 0, loc)
		if cand.After(from) {
			return cand
		}
		return time.Time{}
	}
	if !anyDay(spec) {
		return time.Time{}
	}
	// Anchor the day scan to "today" in the alarm's own zone.
	fl := from.In(loc)
	base := time.Date(fl.Year(), fl.Month(), fl.Day(), spec.Hour, spec.Min, 0, 0, loc)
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

// Label renders a compact human schedule: for a one-off, "once Sat 25 Jul 16:00";
// for weekly, "daily 16:00", "mon,tue,fri 16:00", or "never" (no day selected).
// Weekly days are listed Monday-first.
func Label(spec contracts.AlarmSpec) string {
	hm := clockLabel(spec.Hour, spec.Min)
	if dated(spec) {
		d, err := time.ParseInLocation(dateLayout, strings.TrimSpace(spec.Date), time.UTC)
		if err != nil {
			return hm
		}
		return d.Format("Mon 2 Jan") + " " + hm
	}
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
