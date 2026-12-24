package controller

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/gin-gonic/gin"
)

func GetChannelHealth(c *gin.Context) {
	window := 15 * time.Minute
	switch c.Query("minutes") {
	case "60":
		window = time.Hour
	case "1440":
		window = 24 * time.Hour
	}
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, perfmetrics.ChannelHealth(window))
}
