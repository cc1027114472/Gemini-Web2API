package admin

import (
	"net/http"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/logging"
	"github.com/Mag1cFall/Gemini-Web2API/internal/requestdb"
	"github.com/gin-gonic/gin"
)

// requestTrace 返回单条请求的链路诊断：优先读取内存中的活动/最近请求，否则回落到请求账本
func (h *handler) requestTrace(c *gin.Context) {
	id := c.Param("id")
	for _, item := range logging.ActiveRequests() {
		if item.ID == id {
			info := item
			info.APIKey = ""
			c.Header("Cache-Control", "no-store")
			c.JSON(http.StatusOK, info)
			return
		}
	}
	for _, item := range logging.RecentRequests() {
		if item.ID == id {
			info := item
			info.APIKey = ""
			c.Header("Cache-Control", "no-store")
			c.JSON(http.StatusOK, info)
			return
		}
	}
	if h.Store != nil {
		record, ok, err := h.Store.Request(c.Request.Context(), id)
		if err != nil {
			writeError(c, http.StatusInternalServerError, "trace_failed", "读取请求链路失败")
			return
		}
		if ok {
			c.Header("Cache-Control", "no-store")
			c.JSON(http.StatusOK, requestInfoFromRecord(record))
			return
		}
	}
	writeError(c, http.StatusNotFound, "not_found", "请求记录不存在或已过期")
}

// requestInfoFromRecord 把账本中的请求记录还原为请求链路诊断结构
func requestInfoFromRecord(record requestdb.UsageRecord) logging.RequestInfo {
	started := record.Time
	if record.DurationMS > 0 {
		started = record.Time.Add(-time.Duration(record.DurationMS) * time.Millisecond)
	}
	info := logging.RequestInfo{
		ID: record.ID, ResponseID: record.ResponseID, State: record.State, Protocol: record.Protocol, Method: http.MethodPost,
		Path: record.Path, Model: record.Model, ProviderModel: record.ProviderModel, Thinking: record.Thinking,
		Account: record.Account, APIKeyMask: record.APIKeyLabel, Status: record.Status,
		StartedAt: started, DurationMS: record.DurationMS, QueueMS: record.QueueMS, FirstEventMS: record.FirstEventMS,
		ToolCalls: record.ToolCalls, Error: record.Error, FailureSource: record.FailureSource,
		SessionMode: record.SessionMode, SessionBasis: record.SessionBasis, SessionWaitMS: record.SessionWaitMS,
		SessionWaitTimedOut: record.SessionWaitTimedOut, SessionRebuilt: record.SessionRebuilt,
		SessionRebuildCount: record.SessionRebuildCount, SessionRebuildReason: record.SessionRebuildReason,
		SessionSwitched: record.SessionSwitched, SessionRetryCount: record.SessionRetryCount,
		SessionTrimmedTokens: record.SessionTrimmedTokens, SessionTempPromoted: record.SessionTempPromoted,
		Attempts: record.Attempts,
		Usage: &logging.Usage{
			InputTokens: int(record.InputTokens), ReasoningTokens: int(record.ReasoningTokens), ReplyTokens: int(record.ReplyTokens),
			OutputTokens: int(record.ReasoningTokens + record.ReplyTokens), TotalTokens: int(record.TotalTokens),
		},
	}
	return info
}

// testAlert 向已配置的 Webhook/Telegram 渠道发送一条测试通知
func (h *handler) testAlert(c *gin.Context) {
	if h.Notifier == nil {
		writeError(c, http.StatusBadRequest, "not_configured", "尚未配置 Webhook 或 Telegram 通知渠道")
		return
	}
	if err := h.Notifier.Test(c.Request.Context()); err != nil {
		writeError(c, http.StatusBadGateway, "notify_failed", err.Error())
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"status": h.Notifier.Status()})
}
