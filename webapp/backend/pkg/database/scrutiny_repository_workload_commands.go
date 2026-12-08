package database

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/analogj/scrutiny/webapp/backend/pkg"
	"github.com/analogj/scrutiny/webapp/backend/pkg/models"
)

type workloadCommandFields struct {
	reads  []string
	writes []string
}

func commandFieldsForProtocol(protocol string) workloadCommandFields {
	switch protocol {
	case pkg.DeviceProtocolNvme:
		return workloadCommandFields{
			reads:  []string{"attr.host_reads.value"},
			writes: []string{"attr.host_writes.value"},
		}
	case pkg.DeviceProtocolAta:
		return workloadCommandFields{
			reads:  []string{"attr.devstat_1_48.value", "attr.farm_total_read_commands.value"},
			writes: []string{"attr.devstat_1_32.value", "attr.farm_total_write_commands.value"},
		}
	default:
		return workloadCommandFields{}
	}
}

type workloadCommandSample struct {
	at     time.Time
	reads  commandCounters
	writes commandCounters
}

// Each direction has up to two counters, ordered by preference. Compare a
// counter only against the same source in the preceding usable reading.
type commandCounters [2]*int64

func (previous *commandCounters) advance(current commandCounters) *int64 {
	if current == (commandCounters{}) {
		return nil
	}
	prior := *previous
	*previous = current
	for i, value := range current {
		if value == nil || prior[i] == nil {
			continue
		}
		if *value < *prior[i] {
			return nil // counter reset or wraparound
		}
		delta := *value - *prior[i]
		return &delta
	}
	return nil
}

func (sr *scrutinyRepository) GetWorkloadHistory(ctx context.Context, deviceID, durationKey string) ([]models.WorkloadInterval, error) {
	device, predicate, err := sr.deviceHistoryFilter(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	fields := commandFieldsForProtocol(device.DeviceProtocol)
	if len(fields.reads) == 0 {
		return []models.WorkloadInterval{}, nil
	}
	now := time.Now().UTC()
	start := workloadHistoryStart(durationKey, now)
	query := sr.buildWorkloadCommandQuery(durationKey, start, now, predicate, fields)
	result, err := sr.influxQueryApi.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("querying workload command history: %w", err)
	}
	defer result.Close()

	byTime := make(map[time.Time]workloadCommandSample)
	for result.Next() {
		record := result.Record()
		at := record.Time().UTC()
		sample := byTime[at]
		sample.at = at
		tagged := record.ValueByKey("device_id") == deviceID
		mergeCommandCounters(&sample.reads, fields.reads, record.Values(), tagged)
		mergeCommandCounters(&sample.writes, fields.writes, record.Values(), tagged)
		byTime[at] = sample
	}
	if err := result.Err(); err != nil {
		return nil, fmt.Errorf("reading workload command history: %w", err)
	}

	samples := make([]workloadCommandSample, 0, len(byTime))
	for _, sample := range byTime {
		samples = append(samples, sample)
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i].at.Before(samples[j].at) })
	return bucketWorkloadCommands(samples, durationKey, start, now), nil
}

func mergeCommandCounters(counters *commandCounters, fields []string, values map[string]interface{}, tagged bool) {
	for i, field := range fields {
		if value, ok := extractInt64(values, field); ok && value >= 0 && (counters[i] == nil || tagged) {
			counters[i] = &value
		}
	}
}

func (sr *scrutinyRepository) buildWorkloadCommandQuery(durationKey string, start, now time.Time, predicate string, fields workloadCommandFields) string {
	fieldFilters := make([]string, 0, len(fields.reads)+len(fields.writes))
	for _, direction := range [][]string{fields.reads, fields.writes} {
		for _, field := range direction {
			fieldFilters = append(fieldFilters, fmt.Sprintf("r._field == %q", field))
		}
	}
	query := []string{
		`import "influxdata/influxdb/schema"`,
		fmt.Sprintf(`option now = () => time(v: %q)`, now.Format(time.RFC3339Nano)),
	}
	keys := sr.lookupNestedDurationKeys(durationKey)
	sources := make([]string, 0, len(keys))
	for i, key := range keys {
		bounds := sr.lookupDuration(key)
		if i == len(keys)-1 {
			if start.IsZero() {
				bounds[0] = "0" // All includes the entire retained yearly bucket.
			} else {
				bounds[0] = fmt.Sprintf(`time(v: %q)`, start.Format(time.RFC3339Nano))
			}
		}
		name := key + "Data"
		sources = append(sources, name)
		query = append(query,
			fmt.Sprintf("%s = from(bucket: %q)", name, sr.lookupBucketName(key)),
			fmt.Sprintf("|> range(start: %s, stop: %s)", bounds[0], bounds[1]),
			`|> filter(fn: (r) => r._measurement == "smart")`,
			"|> filter(fn: (r) => "+predicate+")",
			"|> filter(fn: (r) => "+strings.Join(fieldFilters, " or ")+")",
		)
	}
	data := sources[0]
	if len(sources) > 1 {
		data = "union(tables: [" + strings.Join(sources, ", ") + "])"
	}
	return strings.Join(append(query, data, "|> schema.fieldsAsCols()"), "\n")
}

func workloadHistoryStart(durationKey string, now time.Time) time.Time {
	switch durationKey {
	case DURATION_KEY_HOUR:
		return now.Add(-time.Hour)
	case DURATION_KEY_DAY:
		return now.Add(-24 * time.Hour)
	case DURATION_KEY_MONTH:
		return workloadMonthsBefore(now, 1)
	case DURATION_KEY_YEAR:
		return workloadMonthsBefore(now, 12)
	case DURATION_KEY_FOREVER:
		return time.Time{}
	default:
		return now.Add(-7 * 24 * time.Hour)
	}
}

func workloadMonthsBefore(now time.Time, months int) time.Time {
	first := now.AddDate(0, -months, 1-now.Day())
	daysInMonth := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(now.Day(), daysInMonth)-1)
}

func bucketWorkloadCommands(samples []workloadCommandSample, durationKey string, start, stop time.Time) []models.WorkloadInterval {
	if len(samples) < 2 {
		return []models.WorkloadInterval{}
	}
	if start.IsZero() {
		start = samples[0].at
	}
	bins := workloadCommandIntervals(durationKey, start, stop)
	var reads, writes commandCounters
	var index int
	hasDifference := false
	for _, sample := range samples {
		if sample.at.Before(start) || !sample.at.Before(stop) {
			continue
		}
		for !sample.at.Before(bins[index].End) {
			index++
		}
		// The collection timestamp is the point at which the delta is observed.
		// Empty intervals are left unknown, including when a delta spans them.
		bin := &bins[index]
		if delta := reads.advance(sample.reads); delta != nil {
			addCommandCount(&bin.Reads, delta)
			hasDifference = true
		}
		if delta := writes.advance(sample.writes); delta != nil {
			addCommandCount(&bin.Writes, delta)
			hasDifference = true
		}
	}
	if !hasDifference {
		return []models.WorkloadInterval{}
	}
	return bins
}

func addCommandCount(total **int64, delta *int64) {
	if *total == nil {
		*total = delta
	} else {
		**total += *delta
	}
}

func workloadCommandIntervals(durationKey string, start, stop time.Time) []models.WorkloadInterval {
	step := 24 * time.Hour
	months := 0
	switch durationKey {
	case DURATION_KEY_HOUR:
		step = 5 * time.Minute
	case DURATION_KEY_DAY:
		step = time.Hour
	case DURATION_KEY_YEAR:
		months = 1
	case DURATION_KEY_FOREVER:
		switch {
		case stop.Sub(start) <= time.Hour:
			step = 5 * time.Minute
		case stop.Sub(start) <= 24*time.Hour:
			step = time.Hour
		case stop.Sub(start) <= 31*24*time.Hour:
		case stop.Sub(start) <= 366*24*time.Hour:
			months = 1
		default:
			months = 12
		}
	}
	var bins []models.WorkloadInterval
	for at := start; at.Before(stop); {
		end := at.Add(step)
		if months > 0 {
			month := time.Date(at.Year(), at.Month(), 1, 0, 0, 0, 0, time.UTC)
			if months == 12 {
				month = time.Date(at.Year(), time.January, 1, 0, 0, 0, 0, time.UTC)
			}
			end = month.AddDate(0, months, 0)
		}
		if end.After(stop) {
			end = stop
		}
		bins = append(bins, models.WorkloadInterval{Start: at, End: end})
		at = end
	}
	return bins
}
