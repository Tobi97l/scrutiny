package database

import (
	"time"

	"github.com/analogj/scrutiny/webapp/backend/pkg/models"
)

type workloadResolution string

const (
	workloadFiveMinutes workloadResolution = "five_minutes"
	workloadHourly      workloadResolution = "hour"
	workloadDaily       workloadResolution = "day"
	workloadMonthly     workloadResolution = "month"
	workloadYearly      workloadResolution = "year"
)

func workloadHistoryResolution(durationKey string, span time.Duration) workloadResolution {
	switch durationKey {
	case DURATION_KEY_HOUR:
		return workloadFiveMinutes
	case DURATION_KEY_DAY:
		return workloadHourly
	case DURATION_KEY_YEAR:
		return workloadMonthly
	case DURATION_KEY_FOREVER:
		switch {
		case span <= time.Hour:
			return workloadFiveMinutes
		case span <= 24*time.Hour:
			return workloadHourly
		case span <= 31*24*time.Hour:
			return workloadDaily
		case span <= 366*24*time.Hour:
			return workloadMonthly
		default:
			return workloadYearly
		}
	default:
		return workloadDaily
	}
}

func workloadOverviewRange(durationKey string, now time.Time) (start, end time.Time) {
	if durationKey == DURATION_KEY_FOREVER {
		return time.Time{}, now
	}
	resolution := workloadHistoryResolution(durationKey, 0)
	end = resolution.ceil(now)
	switch durationKey {
	case DURATION_KEY_HOUR, DURATION_KEY_DAY:
		count := 12
		if durationKey == DURATION_KEY_DAY {
			count = 24
		}
		start = end
		for range count {
			start = resolution.floor(start.Add(-time.Nanosecond))
		}
	case DURATION_KEY_MONTH:
		start = workloadDaily.floor(workloadMonthsBefore(end, 1))
	case DURATION_KEY_YEAR:
		start = workloadMonthly.floor(end.AddDate(-1, 0, 0))
	default:
		start = workloadMidnight(end.Year(), end.Month(), end.Day()-7, end.Location())
	}
	return start, end
}

func (resolution workloadResolution) floor(at time.Time) time.Time {
	switch resolution {
	case workloadYearly:
		return workloadMidnight(at.Year(), time.January, 1, at.Location())
	case workloadMonthly:
		return workloadMidnight(at.Year(), at.Month(), 1, at.Location())
	case workloadDaily:
		return workloadMidnight(at.Year(), at.Month(), at.Day(), at.Location())
	default:
		// Resolve repeated local hours as distinct instants. If the time zone
		// jumped partway through this hour, look in the preceding offset.
		step := workloadClockStep(resolution)
		for {
			floor := at.Add(-workloadClockRemainder(at, step))
			from, _ := at.ZoneBounds()
			if from.IsZero() || !floor.Before(from) {
				return floor
			}
			at = from.Add(-time.Nanosecond)
		}
	}
}

func (resolution workloadResolution) ceil(at time.Time) time.Time {
	floor := resolution.floor(at)
	if !floor.Before(at) {
		return floor
	}
	return resolution.next(floor)
}

func (resolution workloadResolution) next(at time.Time) time.Time {
	switch resolution {
	case workloadYearly:
		return workloadMidnight(at.Year()+1, time.January, 1, at.Location())
	case workloadMonthly:
		return workloadMidnight(at.Year(), at.Month()+1, 1, at.Location())
	case workloadDaily:
		return workloadMidnight(at.Year(), at.Month(), at.Day()+1, at.Location())
	default:
		step := workloadClockStep(resolution)
		for {
			next := at.Add(step - workloadClockRemainder(at, step))
			_, until := at.ZoneBounds()
			if until.IsZero() || !until.After(at) || next.Before(until) {
				return next
			}
			if workloadClockRemainder(until, step) == 0 {
				return until
			}
			at = until
		}
	}
}

func workloadClockStep(resolution workloadResolution) time.Duration {
	if resolution == workloadFiveMinutes {
		return 5 * time.Minute
	}
	return time.Hour
}

func workloadClockRemainder(at time.Time, step time.Duration) time.Duration {
	return (time.Duration(at.Minute())*time.Minute + time.Duration(at.Second())*time.Second + time.Duration(at.Nanosecond())) % step
}

func workloadMidnight(year int, month time.Month, day int, location *time.Location) time.Time {
	date := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	midnight := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, location)
	actualDate := time.Date(midnight.Year(), midnight.Month(), midnight.Day(), 0, 0, 0, 0, time.UTC)
	if actualDate.Before(date) {
		// Some zones jump over midnight. Use the transition into the requested day.
		_, transition := midnight.ZoneBounds()
		if !transition.IsZero() {
			return transition
		}
	}
	return midnight
}

func workloadHistoryIntervals(resolution workloadResolution, start, stop, observedUntil time.Time) []models.WorkloadInterval {
	var bins []models.WorkloadInterval
	for at := start; at.Before(observedUntil) && at.Before(stop); {
		end := resolution.next(at)
		if end.After(stop) {
			end = stop
		}
		bins = append(bins, models.WorkloadInterval{Start: at, End: end, Resolution: string(resolution)})
		at = end
	}
	return bins
}
