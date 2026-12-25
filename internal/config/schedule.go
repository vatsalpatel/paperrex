package config

import (
	"errors"
	"slices"
	"strings"
	"time"
)

var weekdays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

func clock(s string) (time.Time, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return t, errors.New(s + ` isn't a time like "19:00"`)
	}
	return t, nil
}

func (s Schedule) validate() error {
	_, napErr := clock(s.NapAt)
	_, wakeErr := clock(s.WakeAt)
	errs := []error{napErr, wakeErr}
	if s.NapAt == s.WakeAt {
		errs = append(errs, errors.New("nap_at and wake_at are the same"))
	}
	if len(s.Days) == 0 {
		errs = append(errs, errors.New("days is empty"))
	}
	for _, d := range s.Days {
		if !slices.Contains(weekdays, d) {
			errs = append(errs, errors.New("day "+d+" must be one of "+strings.Join(weekdays, ", ")))
		}
	}
	return errors.Join(errs...)
}

// LastNap returns the latest nap time up to now, or zero without a schedule.
func (s Schedule) LastNap(now time.Time) time.Time { return s.last(s.NapAt, now) }

func (s Schedule) LastWake(now time.Time) time.Time { return s.last(s.WakeAt, now) }

func (s Schedule) last(at string, now time.Time) time.Time {
	t, err := clock(at)
	if !s.Enabled || err != nil {
		return time.Time{}
	}
	for back := range 8 {
		day := time.Date(now.Year(), now.Month(), now.Day()-back, t.Hour(), t.Minute(), 0, 0, now.Location())
		if !day.After(now) && slices.Contains(s.Days, weekdays[day.Weekday()]) {
			return day
		}
	}
	return time.Time{}
}
