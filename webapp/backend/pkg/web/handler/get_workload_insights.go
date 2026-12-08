package handler

import (
	"net/http"

	"github.com/analogj/scrutiny/webapp/backend/pkg/database"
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

	device, err := ResolveDevice(c, logger, deviceRepo)
	if err != nil {
		return
	}
	history, err := deviceRepo.GetWorkloadHistory(c, device.DeviceID, durationKey)
	if err != nil {
		logger.Errorln("An error occurred while retrieving device workload history", err)
		c.JSON(http.StatusInternalServerError, gin.H{"success": false})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"history": history}})
}
