package admin

import (
	"net/http"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/alerts"
	"github.com/gin-gonic/gin"
)

// alertsSnapshot 返回当前运行告警与阈值，供公开面板页顶部告警栏轮询
func (h *handler) alertsSnapshot(c *gin.Context) {
	options := alerts.LoadOptions()
	list := alerts.Evaluate(c.Request.Context(), h.Pool, h.Store, time.Now(), options)
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"alerts": list, "rules": options})
}
