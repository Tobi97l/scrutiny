package database

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/analogj/scrutiny/webapp/backend/pkg"
	"github.com/analogj/scrutiny/webapp/backend/pkg/models"
)

type workloadHistoryFields struct {
	reads, writes           []string
	readVolume, writeVolume []string
	bytesPerUnit            int64
	logicalSectors          bool
}

func workloadHistoryFieldsForProtocol(protocol string) workloadHistoryFields {
	switch protocol {
	case pkg.DeviceProtocolNvme:
		return workloadHistoryFields{
			reads:        []string{"attr.host_reads.value"},
			writes:       []string{"attr.host_writes.value"},
			readVolume:   []string{"attr.data_units_read.value"},
			writeVolume:  []string{"attr.data_units_written.value"},
			bytesPerUnit: nvmeWorkloadUnitBytes,
		}
	case pkg.DeviceProtocolAta:
		return workloadHistoryFields{
			reads:          []string{"attr.devstat_1_48.value", "attr.farm_total_read_commands.value"},
			writes:         []string{"attr.devstat_1_32.value", "attr.farm_total_write_commands.value"},
			readVolume:     []string{"attr.242.raw_value", "attr.devstat_1_40.value"},
			writeVolume:    []string{"attr.241.raw_value", "attr.devstat_1_24.value"},
			bytesPerUnit:   defaultWorkloadBlockSize,
			logicalSectors: true,
		}
	case pkg.DeviceProtocolScsi:
		return workloadHistoryFields{
			readVolume:   []string{"attr.read_gigabytes_processed.value"},
			writeVolume:  []string{"attr.write_gigabytes_processed.value"},
			bytesPerUnit: 1, // The collector already stores these counters in bytes.
		}
	default:
		return workloadHistoryFields{}
	}
}

type workloadHistorySample struct {
	at                      time.Time
	reads, writes           workloadCounters
	readVolume, writeVolume workloadCounters
	logicalBlockSize        int64
}

// Each measurement has up to two counters, ordered by preference. Compare a
// counter only against the same source in the preceding usable reading.
type workloadCounters [2]*int64

func (previous *workloadCounters) advance(current workloadCounters, multiplier int64) *int64 {
	if current == (workloadCounters{}) {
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
		if delta > math.MaxInt64/multiplier {
			return nil
		}
		delta *= multiplier
		return &delta
	}
	return nil
}

func (sr *scrutinyRepository) GetWorkloadHistory(ctx context.Context, deviceID, durationKey string, detail *models.WorkloadHistoryRange) ([]models.WorkloadInterval, error) {
	device, predicate, err := sr.deviceHistoryFilter(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	fields := workloadHistoryFieldsForProtocol(device.DeviceProtocol)
	if len(fields.readVolume) == 0 {
		return []models.WorkloadInterval{}, nil
	}
	now := time.Now().UTC()
	start := workloadHistoryStart(durationKey, now)
	end, queryStart := now, start
	if detail != nil {
		start, end, queryStart = detail.Start, detail.End, detail.BaselineStart
	}
	buckets := workloadHistoryBuckets(durationKey, queryStart, end, now, detail != nil)
	if len(buckets) == 0 {
		return []models.WorkloadInterval{}, nil
	}
	query := sr.buildWorkloadHistoryQuery(buckets, predicate, fields)
	result, err := sr.influxQueryApi.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("querying workload history: %w", err)
	}
	defer result.Close()

	byTime := make(map[time.Time]workloadHistorySample)
	for result.Next() {
		record := result.Record()
		at := record.Time().UTC()
		sample := byTime[at]
		sample.at = at
		tagged := record.ValueByKey("device_id") == deviceID
		values := record.Values()
		mergeWorkloadCounters(&sample.reads, fields.reads, values, tagged)
		mergeWorkloadCounters(&sample.writes, fields.writes, values, tagged)
		mergeWorkloadCounters(&sample.readVolume, fields.readVolume, values, tagged)
		mergeWorkloadCounters(&sample.writeVolume, fields.writeVolume, values, tagged)
		if size := workloadLogicalBlockSize(values); fields.logicalSectors && size > 0 && (sample.logicalBlockSize == 0 || tagged) {
			sample.logicalBlockSize = size
		}
		byTime[at] = sample
	}
	if err := result.Err(); err != nil {
		return nil, fmt.Errorf("reading workload history: %w", err)
	}

	samples := make([]workloadHistorySample, 0, len(byTime))
	for _, sample := range byTime {
		samples = append(samples, sample)
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i].at.Before(samples[j].at) })
	return bucketWorkloadHistory(samples, durationKey, start, end, fields.bytesPerUnit), nil
}

func mergeWorkloadCounters(counters *workloadCounters, fields []string, values map[string]interface{}, tagged bool) {
	for i, field := range fields {
		if value, ok := extractInt64(values, field); ok && value >= 0 && (counters[i] == nil || tagged) {
			counters[i] = &value
		}
	}
}

type workloadHistoryBucket struct {
	key        string
	start, end time.Time
}

func workloadHistoryBuckets(durationKey string, start, end, now time.Time, detail bool) []workloadHistoryBucket {
	if detail && durationKey != DURATION_KEY_YEAR {
		// Daily and finer detail needs raw readings. Archive snapshots cannot
		// recover the activity within an individual week or month.
		return []workloadHistoryBucket{{key: DURATION_KEY_WEEK, start: start, end: end}}
	}

	// Use today's retention cutoffs, even when the displayed interval is in the past.
	var buckets []workloadHistoryBucket
	tierEnd := now
	for _, key := range []string{DURATION_KEY_WEEK, DURATION_KEY_MONTH, DURATION_KEY_YEAR, DURATION_KEY_FOREVER} {
		if detail && key == DURATION_KEY_FOREVER {
			break // Yearly archives cannot supply monthly detail.
		}
		tierStart := workloadHistoryStart(key, now)
		if tierStart.IsZero() {
			tierStart = time.Unix(0, 0).UTC()
		}
		from, to := tierStart, tierEnd
		if from.Before(start) {
			from = start
		}
		if to.After(end) {
			to = end
		}
		if from.Before(to) {
			buckets = append(buckets, workloadHistoryBucket{key: key, start: from, end: to})
		}
		tierEnd = tierStart
	}
	return buckets
}

func (sr *scrutinyRepository) buildWorkloadHistoryQuery(buckets []workloadHistoryBucket, predicate string, fields workloadHistoryFields) string {
	var fieldFilters []string
	for _, direction := range [][]string{fields.reads, fields.writes, fields.readVolume, fields.writeVolume} {
		for _, field := range direction {
			fieldFilters = append(fieldFilters, fmt.Sprintf("r._field == %q", field))
		}
	}
	if fields.logicalSectors {
		fieldFilters = append(fieldFilters, `r._field == "logical_block_size"`)
	}
	query := []string{`import "influxdata/influxdb/schema"`}
	sources := make([]string, 0, len(buckets))
	for _, bucket := range buckets {
		name := bucket.key + "Data"
		sources = append(sources, name)
		query = append(query,
			fmt.Sprintf("%s = from(bucket: %q)", name, sr.lookupBucketName(bucket.key)),
			fmt.Sprintf(`|> range(start: time(v: %q), stop: time(v: %q))`, bucket.start.Format(time.RFC3339Nano), bucket.end.Format(time.RFC3339Nano)),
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

func bucketWorkloadHistory(samples []workloadHistorySample, durationKey string, start, stop time.Time, bytesPerUnit int64) []models.WorkloadInterval {
	if len(samples) < 2 {
		return []models.WorkloadInterval{}
	}
	if start.IsZero() {
		start = samples[0].at
	}
	bins := workloadHistoryIntervals(durationKey, start, stop)
	var reads, writes, readVolume, writeVolume workloadCounters
	var index int
	hasDifference := false
	for _, sample := range samples {
		if !sample.at.Before(stop) {
			break
		}
		if sample.logicalBlockSize > 0 {
			bytesPerUnit = sample.logicalBlockSize
		}
		readDelta := reads.advance(sample.reads, 1)
		writeDelta := writes.advance(sample.writes, 1)
		readBytesDelta := readVolume.advance(sample.readVolume, bytesPerUnit)
		writeBytesDelta := writeVolume.advance(sample.writeVolume, bytesPerUnit)
		if sample.at.Before(start) {
			continue
		}
		for !sample.at.Before(bins[index].End) {
			index++
		}
		// The collection timestamp is the point at which the delta is observed.
		// Empty intervals are left unknown, including when a delta spans them.
		bin := &bins[index]
		addWorkloadDelta(&bin.Reads, readDelta)
		addWorkloadDelta(&bin.Writes, writeDelta)
		addWorkloadDelta(&bin.ReadBytes, readBytesDelta)
		addWorkloadDelta(&bin.WriteBytes, writeBytesDelta)
		hasDifference = hasDifference || bin.Reads != nil || bin.Writes != nil || bin.ReadBytes != nil || bin.WriteBytes != nil
	}
	if !hasDifference {
		return []models.WorkloadInterval{}
	}
	return bins
}

func addWorkloadDelta(total **int64, delta *int64) {
	if delta == nil {
		return
	}
	if *total == nil {
		*total = delta
	} else {
		**total += min(*delta, math.MaxInt64-**total)
	}
}

func workloadHistoryIntervals(durationKey string, start, stop time.Time) []models.WorkloadInterval {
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
