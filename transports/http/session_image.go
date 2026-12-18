// 会话图片端点（票 54，ADR-0015）：GET /sessions/{id}/messages/{message_id}/
// image?variant=preview|original。挂 requireAuth＋requireStepUpGate 的会话
// 视图组，处理器开头再 requireStepUp（与 detail/messages 同款）；校验链在
// 服务层（归属/占位/413/在线/名额），本层只写响应头与流式转发。图片字节
// 边收边写、不整体缓冲；首块前的失败走 JSON 信封，之后失败只能截断响应。
package http

import (
	"net/http"
	"strconv"

	"context"
	"errors"

	"github.com/gin-gonic/gin"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// imageContentTypes 是代理可输出的媒体类型白名单：其它一律
// application/octet-stream；image/svg+xml 刻意不放行（脚本类内容）。
var imageContentTypes = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpg",
	"image/gif":  "gif",
	"image/webp": "webp",
	"image/avif": "avif",
	"image/bmp":  "bmp",
}

// imageContentTypeOf 清洗代理上报的媒体类型：白名单内原样返回，其它一律
// application/octet-stream（nosniff + 白名单双保险）。
func imageContentTypeOf(mediaType string) string {
	if _, ok := imageContentTypes[mediaType]; ok {
		return mediaType
	}
	return "application/octet-stream"
}

// imageFileExtOf 是媒体类型对应的文件扩展名（Content-Disposition 用）。
func imageFileExtOf(mediaType string) string {
	if ext, ok := imageContentTypes[mediaType]; ok {
		return ext
	}
	return "bin"
}

// flushWriter 是逐块冲刷的响应写手：服务层每写一块就立即 Flush（不整体
// 缓冲，plan §3.3）——慢客户端只拖慢自己这一张图，不占服务器内存。
type flushWriter struct {
	gin.ResponseWriter
}

// Write 写出后立即冲刷：取图编排只认 io.Writer，冲刷语义由写手自带。
func (w *flushWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if err == nil {
		w.ResponseWriter.Flush()
	}
	return n, err
}

// Flush 实现 http.Flusher：gin.ResponseWriter 自带 Flush。
func (w *flushWriter) Flush() {
	w.ResponseWriter.Flush()
}

// image 处理 GET /sessions/{id}/messages/{message_id}/image（票 54）。
//
// @Summary     取实时图片
// @Description 按需取一张实时图片（票 54，ADR-0015）：远程对话里 content_type=image 的占位消息按定位向在线远程助手现取，服务器边收边写、不整体缓冲、不落盘。variant=preview（缺省）返回电脑上现缩的长边≤1600 预览，variant=original 返回记录里的原字节（超过 25MiB 上限 413 payload_too_large，不联络代理）。远程助手离线 409 agent_offline；图已不在 404 not_found；并发名额满 429 rate_limited（retry_after=1）；代理未响应 504 agent_offline。响应带 Cache-Control: no-store、X-Content-Type-Options: nosniff、Content-Disposition: inline。门槛同会话读取（邮箱安全验证），未验证 403 step_up_required。
// @Tags        会话
// @Produce     png
// @Security    BearerAuth
// @Param       id         path   string true  "会话行 ID"
// @Param       message_id path   string true  "消息 ID"
// @Param       variant    query  string false "preview 或 original，缺省 preview"
// @Success     200 {string} string "图片字节（流式）"
// @Failure     400 {object} httpx.Envelope "validation_failed：variant 不合法"
// @Failure     401 {object} httpx.Envelope "unauthorized"
// @Failure     403 {object} httpx.Envelope "step_up_required：未通过邮箱安全验证"
// @Failure     404 {object} httpx.Envelope "not_found：会话/消息不存在、不属当前用户或图已不在电脑上"
// @Failure     409 {object} httpx.Envelope "agent_offline：非代理会话或远程助手离线"
// @Failure     413 {object} httpx.Envelope "payload_too_large：原图超过 25MiB 上限"
// @Failure     429 {object} httpx.Envelope "rate_limited：并发名额满（retry_after=1）"
// @Failure     504 {object} httpx.Envelope "agent_offline：远程助手未响应"
// @Router      /api/v1/sessions/{id}/messages/{message_id}/image [get]
func (h *sessionViewHandlers) image(c *gin.Context) {
	// 票 46：与详情/消息同一道二次验证门（会话内容读取）。
	if !requireStepUp(c, h.auth, h.log) {
		return
	}
	variant := c.Query("variant")
	if variant == "" {
		variant = agentserver.ImageVariantPreview
	}
	switch variant {
	case agentserver.ImageVariantPreview, agentserver.ImageVariantOriginal:
	default:
		writeServiceError(c, h.log, services.ValidationError([]model.FieldIssue{{Field: "variant", Rule: "oneof"}}))
		return
	}

	// 首块到达后写头（服务层控制顺序）；之后失败只能截断响应（Content-
	// Length 对不上，客户端按截断拒绝），只记日志。
	started := false
	onStart := func(mediaType string, totalBytes int) {
		started = true
		header := c.Writer.Header()
		header.Set("Content-Type", imageContentTypeOf(mediaType))
		header.Set("Content-Length", strconv.Itoa(totalBytes))
		header.Set("Cache-Control", "no-store")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Content-Disposition", `inline; filename="image.`+imageFileExtOf(mediaType)+`"`)
		header.Set("X-Accel-Buffering", "no")
		c.Writer.WriteHeader(http.StatusOK)
	}
	w := &flushWriter{ResponseWriter: c.Writer}
	_, err := h.agents.FetchImage(c.Request.Context(), userIDOf(c), c.Param("id"), c.Param("message_id"), variant, w, onStart)
	if err == nil {
		return
	}
	if !started {
		// 客户端断开不是服务端错误：安静返回（首块前断开既无响应可写，
		// 也不该按 unhandled service error 打 Error 级日志——审查 #6）。
		if errors.Is(err, context.Canceled) {
			h.log.Info("image request canceled before first chunk",
				"request_id", requestIDOf(c))
			return
		}
		writeServiceError(c, h.log, err)
		return
	}
	h.log.Warn("image stream aborted after headers were written",
		"request_id", requestIDOf(c), "err", err)
}
