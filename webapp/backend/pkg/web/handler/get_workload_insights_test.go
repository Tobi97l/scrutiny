package handler

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/analogj/scrutiny/webapp/backend/pkg/database"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWorkloadDetailRange(t *testing.T) {
	const start = "2024-12-01T11:00:00.123456789+01:00"
	const end = "2024-12-01T12:00:00.123456789+01:00"

	for _, tt := range []struct {
		name       string
		key        string
		start, end string
		baseline   string
		wantErr    bool
	}{
		{name: "overview", key: database.DURATION_KEY_WEEK},
		{name: "hour", key: database.DURATION_KEY_HOUR, start: start, end: end},
		{name: "earlier baseline", key: database.DURATION_KEY_HOUR, start: start, end: end, baseline: "2024-12-01T09:00:00Z"},
		{name: "missing end", key: database.DURATION_KEY_HOUR, start: start, wantErr: true},
		{name: "reversed interval", key: database.DURATION_KEY_HOUR, start: end, end: start, wantErr: true},
		{name: "span exceeds detail duration", key: database.DURATION_KEY_HOUR, start: start, end: "2024-12-01T12:05:00+01:00", wantErr: true},
		{name: "baseline follows start", key: database.DURATION_KEY_HOUR, start: start, end: end, baseline: end, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			values := url.Values{}
			for key, value := range map[string]string{"start": tt.start, "end": tt.end, "baseline_start": tt.baseline} {
				if value != "" {
					values.Set(key, value)
				}
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/?"+values.Encode(), nil)
			detail, err := workloadDetailRange(c, tt.key)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			if tt.start == "" {
				require.Nil(t, detail)
				return
			}
			require.Equal(t, "2024-12-01T10:00:00.123456789Z", detail.Start.Format(time.RFC3339Nano))
			require.Equal(t, time.Hour, detail.End.Sub(detail.Start))
			if tt.baseline == "" {
				require.Equal(t, detail.Start, detail.BaselineStart)
			} else {
				require.Equal(t, tt.baseline, detail.BaselineStart.Format(time.RFC3339Nano))
			}
		})
	}
}

func TestWorkloadDetailRangeAcceptsClockAlignedBars(t *testing.T) {
	now := time.Now().UTC()
	for _, tt := range []struct {
		key        string
		start, end string
	}{
		{database.DURATION_KEY_HOUR, now.Add(-15 * time.Minute).Format(time.RFC3339Nano), now.Add(15 * time.Minute).Format(time.RFC3339Nano)},
		{database.DURATION_KEY_DAY, "2024-10-27T00:00:00+02:00", "2024-10-28T00:00:00+01:00"},
	} {
		values := url.Values{"start": {tt.start}, "end": {tt.end}}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/?"+values.Encode(), nil)
		_, err := workloadDetailRange(c, tt.key)
		require.NoError(t, err)
	}
}
