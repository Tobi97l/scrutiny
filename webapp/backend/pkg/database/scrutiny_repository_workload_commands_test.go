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
	samples := []workloadCommandSample{
		{at: start, reads: commandCounters{ptr(100), ptr(1000)}, writes: commandCounters{ptr(0)}},
		{at: start.Add(5 * time.Minute), reads: commandCounters{ptr(110), ptr(2000)}, writes: commandCounters{ptr(0)}},
		{at: start.Add(7 * time.Minute), reads: commandCounters{nil, ptr(2004)}},
		{at: start.Add(15 * time.Minute), reads: commandCounters{nil, ptr(2)}, writes: commandCounters{ptr(5)}},
		{at: start.Add(16 * time.Minute), reads: commandCounters{nil, ptr(9)}},
		{at: start.Add(time.Hour), reads: commandCounters{nil, ptr(99)}},
	}

	bins := bucketWorkloadCommands(samples, DURATION_KEY_HOUR, start, start.Add(time.Hour))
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

func TestWorkloadCommandIntervals(t *testing.T) {
	stop := time.Date(2026, 3, 31, 12, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		key   string
		count int
		width time.Duration
	}{
		{DURATION_KEY_HOUR, 12, 5 * time.Minute},
		{DURATION_KEY_DAY, 24, time.Hour},
		{DURATION_KEY_WEEK, 7, 24 * time.Hour},
		{DURATION_KEY_MONTH, 31, 24 * time.Hour},
		{DURATION_KEY_YEAR, 13, 12 * time.Hour}, // Partial March, then calendar months.
	} {
		t.Run(tt.key, func(t *testing.T) {
			start := workloadHistoryStart(tt.key, stop)
			bins := workloadCommandIntervals(tt.key, start, stop)
			require.Len(t, bins, tt.count)
			require.Equal(t, start, bins[0].Start)
			require.Equal(t, tt.width, bins[0].End.Sub(start))
			require.Equal(t, stop, bins[len(bins)-1].End)
		})
	}
	require.Equal(t, time.February, workloadHistoryStart(DURATION_KEY_MONTH, stop).Month())
}

func TestWorkloadCommandHistory_Integration(t *testing.T) {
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
			"attr.data_units_read.value": reads, "attr.data_units_written.value": writes,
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
	require.Equal(t, int64(20*512000), summary[id].TotalReadBytes)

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
			history, err := repo.GetWorkloadHistory(ctx, id, tt.key)
			require.NoError(t, err)
			var reads, writes int64
			for _, interval := range history {
				if interval.Reads != nil {
					reads += *interval.Reads
				}
				if interval.Writes != nil {
					writes += *interval.Writes
				}
			}
			require.Equal(t, tt.readCount, reads)
			require.Equal(t, tt.writeCount, writes)
		})
	}
}
