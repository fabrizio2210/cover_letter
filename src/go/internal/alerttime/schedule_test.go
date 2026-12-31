package alerttime

import (
	"testing"
	"time"
)

func TestNextRunDaily(t *testing.T) {
	before := time.Date(2026, 1, 5, 7, 59, 0, 0, time.UTC)
	got, err := NextRun(before, CadenceDaily, 8, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("before hour: got %v want %v", got, want)
	}

	exact := time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC)
	got, err = NextRun(exact, CadenceDaily, 8, 1)
	if err != nil {
		t.Fatal(err)
	}
	want = time.Date(2026, 1, 6, 8, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("exact hour: got %v want %v", got, want)
	}
}

func TestNextRunWeeklyOnMonday(t *testing.T) {
	// Monday before the scheduled hour runs later the same day.
	before := time.Date(2026, 1, 5, 7, 0, 0, 0, time.UTC)
	got, err := NextRun(before, CadenceWeekly, 8, int(time.Monday))
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("before Monday hour: got %v want %v", got, want)
	}

	// Tuesday rolls to the following Monday.
	tuesday := time.Date(2026, 1, 6, 12, 0, 0, 0, time.UTC)
	got, err = NextRun(tuesday, CadenceWeekly, 8, int(time.Monday))
	if err != nil {
		t.Fatal(err)
	}
	want = time.Date(2026, 1, 12, 8, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("Tuesday: got %v want %v", got, want)
	}

	// Exactly at the scheduled time rolls a full week.
	exact := time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC)
	got, err = NextRun(exact, CadenceWeekly, 8, int(time.Monday))
	if err != nil {
		t.Fatal(err)
	}
	want = time.Date(2026, 1, 12, 8, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("exact Monday: got %v want %v", got, want)
	}
}

func TestNextRunRejectsInvalidConfiguration(t *testing.T) {
	now := time.Now().UTC()
	if _, err := NextRun(now, "monthly", 8, 1); err == nil {
		t.Fatal("expected invalid cadence error")
	}
	if _, err := NextRun(now, CadenceDaily, 24, 1); err == nil {
		t.Fatal("expected invalid hour error")
	}
	if _, err := NextRun(now, CadenceWeekly, 8, 7); err == nil {
		t.Fatal("expected invalid weekday error")
	}
}
