// Package alerttime calculates deterministic UTC schedules for job alerts.
package alerttime

import (
	"fmt"
	"time"
)

const (
	CadenceDaily  = "daily"
	CadenceWeekly = "weekly"
)

// ValidateCadence accepts only the supported digest cadences.
func ValidateCadence(cadence string) error {
	switch cadence {
	case CadenceDaily, CadenceWeekly:
		return nil
	default:
		return fmt.Errorf("Invalid cadence")
	}
}

// NextRun returns the next scheduled UTC run strictly after now. Weekly runs
// use Go weekday numbering (Sunday=0, Monday=1).
func NextRun(now time.Time, cadence string, hourUTC int, weekdayUTC int) (time.Time, error) {
	if err := ValidateCadence(cadence); err != nil {
		return time.Time{}, err
	}
	if hourUTC < 0 || hourUTC > 23 {
		return time.Time{}, fmt.Errorf("Invalid digest hour")
	}
	if weekdayUTC < 0 || weekdayUTC > 6 {
		return time.Time{}, fmt.Errorf("Invalid weekly day")
	}

	now = now.UTC()
	candidate := time.Date(now.Year(), now.Month(), now.Day(), hourUTC, 0, 0, 0, time.UTC)
	switch cadence {
	case CadenceDaily:
		if !candidate.After(now) {
			candidate = candidate.AddDate(0, 0, 1)
		}
		return candidate, nil
	case CadenceWeekly:
		daysAhead := (weekdayUTC - int(now.Weekday()) + 7) % 7
		candidate = candidate.AddDate(0, 0, daysAhead)
		if !candidate.After(now) {
			candidate = candidate.AddDate(0, 0, 7)
		}
		return candidate, nil
	default:
		return time.Time{}, fmt.Errorf("Invalid cadence")
	}
}

// NextRunFrom is the same schedule calculation expressed in Unix seconds,
// useful for alert storage and worker comparisons.
func NextRunFrom(nowUnix int64, cadence string, hourUTC int, weekdayUTC int) (time.Time, error) {
	return NextRun(time.Unix(nowUnix, 0).UTC(), cadence, hourUTC, weekdayUTC)
}
