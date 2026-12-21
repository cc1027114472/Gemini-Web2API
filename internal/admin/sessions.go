package admin

import (
	"net/http"

	"github.com/Mag1cFall/Gemini-Web2API/internal/adapter"
	"github.com/gin-gonic/gin"
)

// releaseSession 释放一个网页会话的内存状态、账号绑定与持久化记录
func (h *handler) releaseSession(c *gin.Context) {
	cid := c.Param("id")
	if cid == "" {
		writeError(c, http.StatusBadRequest, "invalid_request", "缺少会话 ID")
		return
	}
	released := adapter.ReleaseSession(h.Pool, cid)
	if released == 0 {
		writeError(c, http.StatusNotFound, "session_not_found", "会话不存在或已过期")
		return
	}
	c.JSON(http.StatusOK, gin.H{"released": released, "cid": cid})
}

// rebuildSession 丢弃会话游标但保留账号绑定，让下一轮在原账号按完整历史重建网页会话
func (h *handler) rebuildSession(c *gin.Context) {
	cid := c.Param("id")
	if cid == "" {
		writeError(c, http.StatusBadRequest, "invalid_request", "缺少会话 ID")
		return
	}
	dropped := adapter.RebuildSession(cid)
	if dropped == 0 {
		writeError(c, http.StatusNotFound, "session_not_found", "会话不存在或已过期")
		return
	}
	c.JSON(http.StatusOK, gin.H{"rebuilt": dropped, "cid": cid})
}
