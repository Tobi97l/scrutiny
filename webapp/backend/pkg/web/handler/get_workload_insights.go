package handler

import (
	"fmt"
	"net/http"
	"time"

	"github.com/analogj/scrutiny/webapp/backend/pkg/database"
	"github.com/analogj/scrutiny/webapp/backend/pkg/models"
	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
)

func GetWorkloadInsights(c *gin.Context) {
	logger := c.MustGet("LOGGER").(*logrus.Entry)
	deviceRepo := c.MustGet("DEVICE_REPOSITORY").(database.DeviceRepo)

	durationKey := c.DefaultQuery("duration_key", "week")

	workload, err := deviceRepo.GetWorkloadInsights(c, durationKey)
	if err != nil {
		logger.Errorln("An error occurred while retrieving workload insights", err)
		c.JSON(http.StatusInternalServerError, gin.H{"success": false})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": map[string]interface{}{
			"workload": workload,
		},
	})
}

func GetDeviceWorkload(c *gin.Context) {
	logger := c.MustGet("LOGGER").(*logrus.Entry)
	deviceRepo := c.MustGet("DEVICE_REPOSITORY").(database.DeviceRepo)
	durationKey := c.DefaultQuery("duration_key", database.DURATION_KEY_WEEK)
	switch durationKey {
	case database.DURATION_KEY_HOUR, database.DURATION_KEY_DAY, database.DURATION_KEY_WEEK,
		database.DURATION_KEY_MONTH, database.DURATION_KEY_YEAR, database.DURATION_KEY_FOREVER:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Invalid workload duration"})
		return
	}
	zone := c.DefaultQuery("timezone", "UTC")
	location, err := time.LoadLocation(zone)
	if err != nil || zone == "Local" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Invalid workload timezone"})
		return
	}
	detail, err := workloadDetailRange(c, durationKey)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}

	device, err := ResolveDevice(c, logger, deviceRepo)
	if err != nil {
		return
	}
	history, err := deviceRepo.GetWorkloadHistory(c, device.DeviceID, durationKey, location, detail)
	if err != nil {
		logger.Errorln("An error occurred while retrieving device workload history", err)
		c.JSON(http.StatusInternalServerError, gin.H{"success": false})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"history": history}})
}

func workloadDetailRange(c *gin.Context, durationKey string) (*models.WorkloadHistoryRange, error) {
	query := c.Request.URL.Query()
	if !query.Has("start") && !query.Has("end") && !query.Has("baseline_start") {
		return nil, nil
	}

	var maxSpan time.Duration
	switch durationKey {
	case database.DURATION_KEY_HOUR:
		maxSpan = time.Hour
	case database.DURATION_KEY_DAY:
		maxSpan = 26 * time.Hour // Local days can be longer when clocks move back.
	case database.DURATION_KEY_MONTH:
		maxSpan = 32 * 24 * time.Hour
	case database.DURATION_KEY_YEAR:
		maxSpan = 367 * 24 * time.Hour
	default:
		return nil, fmt.Errorf("invalid workload detail duration")
	}
	start, startErr := time.Parse(time.RFC3339Nano, query.Get("start"))
	end, endErr := time.Parse(time.RFC3339Nano, query.Get("end"))
	if startErr != nil || endErr != nil || start.Unix() < 0 || !end.After(start) || end.Sub(start) > maxSpan || start.After(time.Now()) {
		return nil, fmt.Errorf("invalid workload detail start or end")
	}
	baseline := start
	if query.Has("baseline_start") {
		var err error
		baseline, err = time.Parse(time.RFC3339Nano, query.Get("baseline_start"))
		if err != nil || baseline.Unix() < 0 || baseline.After(start) {
			return nil, fmt.Errorf("invalid workload detail baseline")
		}
	}
	return &models.WorkloadHistoryRange{Start: start.UTC(), End: end.UTC(), BaselineStart: baseline.UTC()}, nil
}
