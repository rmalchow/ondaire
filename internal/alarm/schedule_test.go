package alarm

import (
	"testing"
	"time"
	_ "time/tzdata" // embedded zones so the tz test passes without system zoneinfo

	"ondaire/internal/contracts"
)

func TestDueAt(t *testing.T) {
	spec := contracts.AlarmSpec{Days: days(1, 2, 5), Hour: 16, Min: 0} // mon,tue,fri 16:00
	// 2026-07-24 is a Friday.
	fri := time.Date(2026, 7, 24, 16, 0, 30, 0, time.UTC)
	if !DueAt(spec, fri) {
		t.Fatalf("expected due on Fri 16:00")
	}
	if DueAt(spec, fri.Add(time.Minute)) {
		t.Fatalf("should not be due at 16:01")
	}
	wed := time.Date(2026, 7, 22, 16, 0, 0, 0, time.UTC) // Wednesday
	if DueAt(spec, wed) {
		t.Fatalf("should not be due on an unselected day")
	}
}

func TestNextExecution(t *testing.T) {
	spec := contracts.AlarmSpec{Days: days(1, 2, 5), Hour: 16, Min: 0}
	// Friday 17:00 → next hit is Monday 16:00.
	from := time.Date(2026, 7, 24, 17, 0, 0, 0, time.UTC)
	next := NextExecution(spec, from)
	if next.Weekday() != time.Monday || next.Hour() != 16 || next.Minute() != 0 {
		t.Fatalf("expected Mon 16:00, got %v", next)
	}
	// Friday 15:00 → same day 16:00.
	from = time.Date(2026, 7, 24, 15, 0, 0, 0, time.UTC)
	next = NextExecution(spec, from)
	if next.Weekday() != time.Friday || next.Hour() != 16 {
		t.Fatalf("expected same-day Fri 16:00, got %v", next)
	}
	// No days selected → zero time.
	if got := NextExecution(contracts.AlarmSpec{Hour: 16}, from); !got.IsZero() {
		t.Fatalf("expected zero time for no days, got %v", got)
	}
}

func TestDueAtHonorsTimezone(t *testing.T) {
	spec := contracts.AlarmSpec{Tz: "America/New_York", Days: days(0, 1, 2, 3, 4, 5, 6), Hour: 7, Min: 0}
	// 2026-07-24 11:00 UTC == 07:00 EDT (UTC-4).
	if !DueAt(spec, time.Date(2026, 7, 24, 11, 0, 0, 0, time.UTC)) {
		t.Fatalf("expected due at 07:00 America/New_York (11:00 UTC)")
	}
	// 07:00 UTC is not 07:00 in New York.
	if DueAt(spec, time.Date(2026, 7, 24, 7, 0, 0, 0, time.UTC)) {
		t.Fatalf("must not be due at 07:00 UTC when the zone is New_York")
	}
	// Next execution is an absolute instant at 07:00 New York time.
	next := NextExecution(spec, time.Date(2026, 7, 24, 6, 0, 0, 0, time.UTC))
	if next.In(time.UTC).Hour() != 11 {
		t.Fatalf("expected next at 11:00 UTC (07:00 EDT), got %v", next.In(time.UTC))
	}
}

func TestLabel(t *testing.T) {
	cases := []struct {
		spec contracts.AlarmSpec
		want string
	}{
		{contracts.AlarmSpec{Days: days(1, 2, 5), Hour: 16, Min: 0}, "mon,tue,fri 16:00"},
		{contracts.AlarmSpec{Days: days(0, 1, 2, 3, 4, 5, 6), Hour: 7, Min: 30}, "daily 07:30"},
		{contracts.AlarmSpec{Days: days(0), Hour: 9, Min: 5}, "sun 09:05"},
		{contracts.AlarmSpec{Hour: 9, Min: 5}, "never"},
	}
	for _, c := range cases {
		if got := Label(c.spec); got != c.want {
			t.Errorf("Label(%v) = %q, want %q", c.spec.Days, got, c.want)
		}
	}
}
