package app

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type cronSchedule struct {
	minute, hour, day, month, weekday cronField
}

type cronField struct {
	values map[int]bool
	wild   bool
}

func nextCron(after time.Time, expression string) (time.Time, error) {
	schedule, err := parseCron(expression)
	if err != nil {
		return time.Time{}, err
	}
	start := after.Truncate(time.Minute).Add(time.Minute)
	end := start.AddDate(1, 0, 0)
	for candidate := start; candidate.Before(end); candidate = candidate.Add(time.Minute) {
		if schedule.matches(candidate) {
			return candidate, nil
		}
	}
	return time.Time{}, fmt.Errorf("cron %q has no occurrence in the next year", expression)
}

// ShortestCheckInterval returns the shortest time between two checks that a
// channel's schedule can lead to; zero means the default schedule.
func ShortestCheckInterval(options domain.ChannelOptions) (time.Duration, error) {
	if options.Cron == "" {
		return options.Interval, nil
	}
	schedule, err := parseCron(options.Cron)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrInvalidChannelPolicy, err)
	}
	// Matching minutes repeat in every matching hour, so the gap across the full
	// hour counts as well.
	first, previous, shortest := -1, -1, 60
	for minute := range 60 {
		if !schedule.minute.values[minute] {
			continue
		}
		if previous >= 0 {
			shortest = min(shortest, minute-previous)
		} else {
			first = minute
		}
		previous = minute
	}
	return time.Duration(min(shortest, first+60-previous)) * time.Minute, nil
}

func parseCron(expression string) (cronSchedule, error) {
	parts := strings.Fields(expression)
	if len(parts) != 5 {
		return cronSchedule{}, fmt.Errorf("cron %q must have five fields", expression)
	}
	parse := func(raw string, minimum, maximum int, weekday bool) (cronField, error) {
		return parseCronField(raw, minimum, maximum, weekday)
	}
	var schedule cronSchedule
	var err error
	if schedule.minute, err = parse(parts[0], 0, 59, false); err != nil {
		return cronSchedule{}, err
	}
	if schedule.hour, err = parse(parts[1], 0, 23, false); err != nil {
		return cronSchedule{}, err
	}
	if schedule.day, err = parse(parts[2], 1, 31, false); err != nil {
		return cronSchedule{}, err
	}
	if schedule.month, err = parse(parts[3], 1, 12, false); err != nil {
		return cronSchedule{}, err
	}
	if schedule.weekday, err = parse(parts[4], 0, 7, true); err != nil {
		return cronSchedule{}, err
	}
	return schedule, nil
}

func parseCronField(raw string, minimum, maximum int, weekday bool) (cronField, error) {
	field := cronField{values: make(map[int]bool), wild: raw == "*"}
	for _, part := range strings.Split(raw, ",") {
		base, step, err := cronPart(part)
		if err != nil {
			return cronField{}, err
		}
		start, end, err := cronRange(base, minimum, maximum)
		if err != nil {
			return cronField{}, err
		}
		for value := start; value <= end; value += step {
			normalized := value
			if weekday && normalized == 7 {
				normalized = 0
			}
			field.values[normalized] = true
		}
	}
	return field, nil
}

func cronPart(part string) (base string, step int, err error) {
	base, rawStep, found := strings.Cut(part, "/")
	step = 1
	if found {
		step, err = strconv.Atoi(rawStep)
		if err != nil || step <= 0 {
			return "", 0, fmt.Errorf("invalid cron step %q", part)
		}
	}
	if base == "" {
		return "", 0, fmt.Errorf("invalid cron part %q", part)
	}
	return base, step, nil
}

func cronRange(base string, minimum, maximum int) (int, int, error) {
	if base == "*" {
		return minimum, maximum, nil
	}
	first, last, rangeFound := strings.Cut(base, "-")
	start, err := strconv.Atoi(first)
	if err != nil || start < minimum || start > maximum {
		return 0, 0, fmt.Errorf("cron value %q is outside %d-%d", first, minimum, maximum)
	}
	if !rangeFound {
		return start, start, nil
	}
	end, err := strconv.Atoi(last)
	if err != nil || end < start || end > maximum {
		return 0, 0, fmt.Errorf("cron range %q is outside %d-%d", base, minimum, maximum)
	}
	return start, end, nil
}

func (s cronSchedule) matches(value time.Time) bool {
	day := s.day.values[value.Day()]
	weekday := s.weekday.values[int(value.Weekday())]
	dayMatch := day || weekday
	if !s.day.wild && !s.weekday.wild {
		dayMatch = day || weekday
	} else if s.day.wild {
		dayMatch = weekday
	} else if s.weekday.wild {
		dayMatch = day
	}
	return s.minute.values[value.Minute()] &&
		s.hour.values[value.Hour()] &&
		dayMatch &&
		s.month.values[int(value.Month())]
}

func channelCheckTime(
	channel domain.Channel,
	now time.Time,
) (quiet bool, until time.Time, err error) {
	if channel.Options.QuietStart == "" || channel.Options.QuietEnd == "" {
		return false, time.Time{}, nil
	}
	start, err := clockMinute(channel.Options.QuietStart)
	if err != nil {
		return false, time.Time{}, err
	}
	end, err := clockMinute(channel.Options.QuietEnd)
	if err != nil {
		return false, time.Time{}, err
	}
	startMinute := start.hour*60 + start.minute
	endMinute := end.hour*60 + end.minute
	if startMinute == endMinute {
		return false, time.Time{}, errors.New("channel quiet start and end must differ")
	}
	if !inQuietHours(now, startMinute, endMinute) {
		return false, time.Time{}, nil
	}

	// Re-evaluate at offset changes: a clock jump may skip or repeat the end time.
	for cursor := now; ; {
		day := cursor.Day()
		if startMinute > endMinute && cursor.Hour()*60+cursor.Minute() >= startMinute {
			day++
		}
		_, offset := cursor.Zone()
		endAt := time.Date(cursor.Year(), cursor.Month(), day, end.hour, end.minute, 0, 0, time.UTC).
			Add(-time.Duration(offset) * time.Second).In(now.Location())
		_, transition := cursor.ZoneBounds()
		if transition.IsZero() || endAt.Before(transition) {
			return true, endAt, nil
		}
		if !inQuietHours(transition, startMinute, endMinute) {
			return true, transition, nil
		}
		cursor = transition
	}
}

func inQuietHours(at time.Time, start, end int) bool {
	minute := at.Hour()*60 + at.Minute()
	if start < end {
		return minute >= start && minute < end
	}
	return minute >= start || minute < end
}

type clockValue struct {
	hour, minute int
}

func clockMinute(raw string) (clockValue, error) {
	parts := strings.Split(raw, ":")
	if len(parts) != 2 {
		return clockValue{}, fmt.Errorf("quiet time %q must be HH:MM", raw)
	}
	hour, err := strconv.Atoi(parts[0])
	if err != nil || hour < 0 || hour > 23 {
		return clockValue{}, fmt.Errorf("quiet time %q has an invalid hour", raw)
	}
	minute, err := strconv.Atoi(parts[1])
	if err != nil || minute < 0 || minute > 59 {
		return clockValue{}, fmt.Errorf("quiet time %q has an invalid minute", raw)
	}
	return clockValue{hour: hour, minute: minute}, nil
}
