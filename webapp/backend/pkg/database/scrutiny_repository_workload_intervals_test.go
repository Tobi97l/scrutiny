package database

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/analogj/scrutiny/webapp/backend/pkg"
	"github.com/analogj/scrutiny/webapp/backend/pkg/models"
	influxdb2 "github.com/influxdata/influxdb-client-go/v2"
	"github.com/influxdata/influxdb-client-go/v2/api/write"
	"github.com/stretchr/testify/require"
)

func TestWorkloadCommandBucketsKeepGapsAndMeasuredZeros(t *testing.T) {
	start := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	ptr := func(n int64) *int64 { return &n }
	samples := []workloadHistorySample{
		{at: start, reads: workloadCounters{ptr(100), ptr(1000)}, writes: workloadCounters{ptr(0)}},
		{at: start.Add(5 * time.Minute), reads: workloadCounters{ptr(110), ptr(2000)}, writes: workloadCounters{ptr(0)}},
		{at: start.Add(7 * time.Minute), reads: workloadCounters{nil, ptr(2004)}},
		{at: start.Add(15 * time.Minute), reads: workloadCounters{nil, ptr(2)}, writes: workloadCounters{ptr(5)}},
		{at: start.Add(16 * time.Minute), reads: workloadCounters{nil, ptr(9)}},
		{at: start.Add(time.Hour), reads: workloadCounters{nil, ptr(99)}},
	}

	stop := start.Add(time.Hour)
	bins := bucketWorkloadHistory(samples, DURATION_KEY_HOUR, start, stop, stop, defaultWorkloadBlockSize)
	require.Len(t, bins, 12)
	require.Nil(t, bins[0].Reads) // First reading supplies the baseline.
	require.Equal(t, start.Add(5*time.Minute), bins[1].Start)
	require.Equal(t, ptr(14), bins[1].Reads) // Prefer Device Statistics, then use the comparable FARM pair.
	require.Equal(t, ptr(0), bins[1].Writes)
	require.Nil(t, bins[2].Reads)
	require.Nil(t, bins[2].Writes)
	require.Equal(t, ptr(7), bins[3].Reads) // The reset contributes no delta.
	require.Equal(t, ptr(5), bins[3].Writes)
	require.Nil(t, bins[11].Reads) // The interval end is exclusive.
}

func TestWorkloadHistoryIntervals(t *testing.T) {
	now := time.Date(2026, 3, 31, 12, 37, 29, 0, time.UTC)
	for _, tt := range []struct {
		key        string
		count      int
		start, end string
	}{
		{DURATION_KEY_HOUR, 12, "2026-03-31T11:40:00Z", "2026-03-31T12:40:00Z"},
		{DURATION_KEY_DAY, 24, "2026-03-30T13:00:00Z", "2026-03-31T13:00:00Z"},
		{DURATION_KEY_WEEK, 7, "2026-03-25T00:00:00Z", "2026-04-01T00:00:00Z"},
		{DURATION_KEY_MONTH, 31, "2026-03-01T00:00:00Z", "2026-04-01T00:00:00Z"},
		{DURATION_KEY_YEAR, 12, "2025-04-01T00:00:00Z", "2026-04-01T00:00:00Z"},
	} {
		t.Run(tt.key, func(t *testing.T) {
			start, stop := workloadOverviewRange(tt.key, now)
			resolution := workloadHistoryResolution(tt.key, 0)
			bins := workloadHistoryIntervals(resolution, start, stop, now)
			require.Len(t, bins, tt.count)
			require.Equal(t, tt.start, bins[0].Start.Format(time.RFC3339))
			require.Equal(t, tt.end, bins[len(bins)-1].End.Format(time.RFC3339))
			require.Equal(t, string(resolution), bins[0].Resolution)
		})
	}
	require.Equal(t, time.February, workloadHistoryStart(DURATION_KEY_MONTH, now).Month())
}

func TestWorkloadLocalClockBoundaries(t *testing.T) {
	kathmandu, err := time.LoadLocation("Asia/Kathmandu")
	require.NoError(t, err)
	now := time.Date(2026, 3, 31, 12, 37, 29, 0, kathmandu)
	start, end := workloadOverviewRange(DURATION_KEY_DAY, now)
	require.Equal(t, "2026-03-30T13:00:00+05:45", start.Format(time.RFC3339))
	require.Equal(t, "2026-03-31T13:00:00+05:45", end.Format(time.RFC3339))

	berlin, err := time.LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	for _, tt := range []struct {
		month time.Month
		day   int
		count int
	}{
		{time.March, 29, 23},
		{time.October, 25, 25},
	} {
		start := time.Date(2026, tt.month, tt.day, 0, 0, 0, 0, berlin)
		end := workloadDaily.next(start)
		bins := workloadHistoryIntervals(workloadHourly, start, end, end)
		require.Len(t, bins, tt.count)
		for i, bin := range bins {
			require.Equal(t, 0, bin.Start.Minute())
			require.Equal(t, 0, bin.End.Minute())
			if i > 0 {
				require.Equal(t, bins[i-1].End, bin.Start)
			}
		}
	}
}

func TestWorkloadCurrentBarOnlyUsesAvailableReadings(t *testing.T) {
	start := time.Date(2026, 3, 31, 12, 0, 0, 0, time.UTC)
	end, now := start.Add(time.Hour), start.Add(7*time.Minute)
	before, current, future := int64(50), int64(57), int64(500)
	samples := []workloadHistorySample{
		{at: start.Add(-time.Minute), readVolume: workloadCounters{&before}},
		{at: start.Add(6 * time.Minute), readVolume: workloadCounters{&current}},
		{at: start.Add(8 * time.Minute), readVolume: workloadCounters{&future}},
	}
	bins := bucketWorkloadHistory(samples, DURATION_KEY_HOUR, start, end, now, 1)
	require.Len(t, bins, 2)
	require.Nil(t, bins[0].ReadBytes)
	require.Equal(t, start.Add(10*time.Minute), bins[1].End)
	require.Equal(t, [4]int64{0, 0, 7, 0}, workloadHistoryTotals(bins))
}

func TestWorkloadHistory_Integration(t *testing.T) {
	ResetMigrationGuardForTests()
	repo := newSharedWWNIntegrationRepository(t, integrationInfluxHost(t))
	ctx := context.Background()
	now := time.Now().UTC()
	id := fmt.Sprintf("workload-commands-%d", now.UnixNano())
	device := models.Device{DeviceID: id, WWN: id, DeviceProtocol: pkg.DeviceProtocolNvme}
	require.NoError(t, repo.gormClient.Create(&device).Error)
	yearlyBucket := repo.lookupBucketName(DURATION_KEY_FOREVER)
	org := repo.appConfig.GetString(cfgInfluxDBOrg)
	t.Cleanup(func() {
		_ = repo.deleteDeviceInfluxHistory(context.Background(), &device, true)
		_ = repo.influxClient.DeleteAPI().DeleteWithName(context.Background(), org, yearlyBucket,
			now.AddDate(-12, 0, 0), now.AddDate(-10, 0, 0), fmt.Sprintf("device_wwn=%q", device.WWN))
	})

	point := func(at time.Time, tagged bool, reads, writes int64) *write.Point {
		tags := map[string]string{"device_wwn": device.WWN}
		if tagged {
			tags["device_id"] = device.DeviceID
		}
		return influxdb2.NewPoint("smart", tags, map[string]interface{}{
			"attr.host_reads.value": reads, "attr.host_writes.value": writes,
			"attr.data_units_read.value": reads * 4, "attr.data_units_written.value": writes * 3,
		}, at)
	}
	require.NoError(t, repo.influxWriteApi.WritePoint(ctx,
		point(now.Add(-37*time.Minute), false, 300, 100),
		point(now.Add(-36*time.Minute), true, 314, 106),
		point(now.Add(-2*time.Minute), true, 320, 106),
	))
	yearly := repo.influxClient.WriteAPIBlocking(org, yearlyBucket)
	require.NoError(t, yearly.WritePoint(ctx, point(now.AddDate(-11, 0, 0), false, 100, 25)))

	summary, err := repo.GetWorkloadInsights(ctx, DURATION_KEY_HOUR)
	require.NoError(t, err)
	require.Equal(t, 20*4*nvmeWorkloadUnitBytes, summary[id].TotalReadBytes)

	for _, tt := range []struct {
		key        string
		readCount  int64
		writeCount int64
	}{
		{DURATION_KEY_HOUR, 20, 6},
		{DURATION_KEY_DAY, 20, 6},
		{DURATION_KEY_WEEK, 20, 6},
		{DURATION_KEY_MONTH, 20, 6},
		{DURATION_KEY_YEAR, 20, 6},
		{DURATION_KEY_FOREVER, 220, 81},
	} {
		t.Run(tt.key, func(t *testing.T) {
			history, err := repo.GetWorkloadHistory(ctx, id, tt.key, time.UTC, nil)
			require.NoError(t, err)
			require.Equal(t, [4]int64{tt.readCount, tt.writeCount, tt.readCount * 4 * nvmeWorkloadUnitBytes, tt.writeCount * 3 * nvmeWorkloadUnitBytes}, workloadHistoryTotals(history))
		})
	}

	for _, tt := range []struct {
		protocol string
		fields   func(read, write int64) map[string]interface{}
		unit     int64
	}{
		{pkg.DeviceProtocolAta, func(read, write int64) map[string]interface{} {
			return map[string]interface{}{"logical_block_size": int64(4096), "attr.242.raw_value": read, "attr.devstat_1_24.value": write}
		}, 4096},
		{pkg.DeviceProtocolScsi, func(read, write int64) map[string]interface{} {
			return map[string]interface{}{"attr.read_gigabytes_processed.value": read, "attr.write_gigabytes_processed.value": write}
		}, 1},
	} {
		t.Run(tt.protocol, func(t *testing.T) {
			deviceID := id + tt.protocol
			drive := models.Device{DeviceID: deviceID, WWN: deviceID, DeviceProtocol: tt.protocol}
			require.NoError(t, repo.gormClient.Create(&drive).Error)
			t.Cleanup(func() { _ = repo.deleteDeviceInfluxHistory(context.Background(), &drive, true) })
			tags := map[string]string{"device_id": deviceID, "device_wwn": deviceID}
			require.NoError(t, repo.influxWriteApi.WritePoint(ctx,
				influxdb2.NewPoint("smart", tags, tt.fields(1000, 100), now.Add(-15*time.Minute)),
				influxdb2.NewPoint("smart", tags, tt.fields(1250, 100), now.Add(-5*time.Minute)),
			))
			history, err := repo.GetWorkloadHistory(ctx, deviceID, DURATION_KEY_HOUR, time.UTC, nil)
			require.NoError(t, err)
			require.Equal(t, [4]int64{0, 0, 250 * tt.unit, 0}, workloadHistoryTotals(history))
			require.True(t, containsMeasuredZeroWrite(history), "a measured zero must be returned as a value")
		})
	}

	t.Run("historical bars use exact bounds and the parent baseline", func(t *testing.T) {
		baseline := now.Add(-7 * 24 * time.Hour)
		dayStart := now.AddDate(0, 0, -4).Truncate(24 * time.Hour)
		dayEnd := dayStart.Add(24 * time.Hour)
		hourStart := dayStart.Add(2 * time.Hour)
		hourEnd := hourStart.Add(time.Hour)
		require.NoError(t, repo.influxWriteApi.WritePoint(ctx,
			point(dayStart.Add(-25*time.Minute), false, 100, 50),
			point(dayStart.Add(-5*time.Minute), true, 104, 55),
			point(dayStart, true, 107, 55),
			point(hourStart, true, 109, 56),
			point(hourStart.Add(7*time.Minute), true, 110, 56),
			point(hourEnd, true, 115, 57),
			point(dayEnd, true, 120, 58),
		))

		assertDetail := func(key string, start, end time.Time, count int, reads, writes int64) {
			t.Helper()
			detail := &models.WorkloadHistoryRange{Start: start, End: end, BaselineStart: baseline}
			intervals, err := repo.GetWorkloadHistory(ctx, id, key, time.UTC, detail)
			require.NoError(t, err)
			require.Len(t, intervals, count)
			require.Equal(t, start, intervals[0].Start)
			require.Equal(t, end, intervals[count-1].End)
			require.NotNil(t, intervals[0].ReadBytes, "the baseline must preserve the first subinterval")
			require.Equal(t, [4]int64{reads, writes, reads * 4 * nvmeWorkloadUnitBytes, writes * 3 * nvmeWorkloadUnitBytes}, workloadHistoryTotals(intervals))
		}
		assertDetail(DURATION_KEY_DAY, dayStart, dayEnd, 24, 11, 2)
		assertDetail(DURATION_KEY_HOUR, hourStart, hourEnd, 12, 3, 1)

		oldStart := now.AddDate(-11, 0, -1)
		archivedDetail := &models.WorkloadHistoryRange{Start: oldStart, End: oldStart.AddDate(1, 0, 0), BaselineStart: oldStart}
		history, err := repo.GetWorkloadHistory(ctx, id, DURATION_KEY_YEAR, time.UTC, archivedDetail)
		require.NoError(t, err)
		require.Empty(t, history, "yearly snapshots cannot supply monthly detail")
	})
}

func workloadHistoryTotals(history []models.WorkloadInterval) [4]int64 {
	var totals [4]int64
	for _, interval := range history {
		for i, value := range []*int64{interval.Reads, interval.Writes, interval.ReadBytes, interval.WriteBytes} {
			if value != nil {
				totals[i] += *value
			}
		}
	}
	return totals
}

func containsMeasuredZeroWrite(history []models.WorkloadInterval) bool {
	for _, interval := range history {
		if interval.WriteBytes != nil && *interval.WriteBytes == 0 {
			return true
		}
	}
	return false
}
