package handlers

import (
	"encoding/json"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"mailcat/internal/database"
	"mailcat/internal/models"
)

type EmailHandler struct {
	db        *database.DB
	authToken string
}

func NewEmailHandler(db *database.DB, authToken string) *EmailHandler {
	return &EmailHandler{
		db:        db,
		authToken: authToken,
	}
}

// AuthMiddleware 验证API令牌（支持 Authorization 请求头和 URL query 参数）
func (h *EmailHandler) AuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		authorized := false

		// 方式1：Authorization: Bearer <token> 请求头
		if header := c.GetHeader("Authorization"); header == "Bearer "+h.authToken {
			authorized = true
		}

		// 方式2：URL query 参数 ?token=<token>
		if !authorized {
			if queryToken := c.Query("token"); queryToken == h.authToken {
				authorized = true
			}
		}

		if !authorized {
			c.JSON(http.StatusUnauthorized, gin.H{
				"error": "Unauthorized",
			})
			c.Abort()
			return
		}

		c.Next()
	}
}

// ReceiveEmail 接收来自Cloudflare Worker的邮件
func (h *EmailHandler) ReceiveEmail(c *gin.Context) {
	var emailReq models.EmailRequest
	if err := c.ShouldBindJSON(&emailReq); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "Invalid request body",
			"details": err.Error(),
		})
		return
	}

	// 在接收边界完成唯一一次解码，随后入库的字段均为解码后的内容。
	// 解析或解码失败必须拒绝接收，不能把不可信的原文静默入库。
	if err := decodeEmailRequest(&emailReq); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":   "Failed to decode email",
			"details": err.Error(),
		})
		return
	}

	email, err := h.db.SaveEmail(&emailReq)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "Failed to save email",
			"details": err.Error(),
		})
		return
	}

	c.JSON(http.StatusCreated, gin.H{
		"message": "Email received successfully",
		"email":   email,
	})
}

// GetEmails 获取邮件列表
func (h *EmailHandler) GetEmails(c *gin.Context) {
	pageStr := c.DefaultQuery("page", "1")
	limitStr := c.DefaultQuery("limit", "20")

	page, err := strconv.Atoi(pageStr)
	if err != nil || page < 1 {
		page = 1
	}

	limit, err := strconv.Atoi(limitStr)
	if err != nil || limit < 1 || limit > 100 {
		limit = 20
	}

	response, err := h.db.GetEmails(page, limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "Failed to get emails",
			"details": err.Error(),
		})
		return
	}

	// 清理返回字段：只返回核心字段（发件人，收件人，收件时间，主题，内容）
	optimizedEmails := make([]gin.H, len(response.Emails))
	for i, email := range response.Emails {
		normalizeStoredEmail(&email)

		// 清理发件人和收件人字段，移除多余的格式
		from := cleanEmailAddress(email.From)
		to := cleanEmailAddress(email.To)

		optimizedEmails[i] = gin.H{
			"id":          email.ID,
			"from":        from,             // 发件人（已清理）
			"to":          to,               // 收件人（已清理）
			"received_at": email.ReceivedAt, // 收件时间
			"subject":     email.Subject,    // 主题（入库时已解码）
			"content":     email.Body,       // 纯文本内容（入库时已解码）
		}
	}

	optimizedResponse := gin.H{
		"emails": optimizedEmails,
		"total":  response.Total,
		"page":   response.Page,
		"limit":  response.Limit,
	}

	c.JSON(http.StatusOK, optimizedResponse)
}

// GetEmailByID 根据ID获取单个邮件
func (h *EmailHandler) GetEmailByID(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "Invalid email ID",
		})
		return
	}

	email, err := h.db.GetEmailByID(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{
			"error": "Email not found",
		})
		return
	}

	// 旧行可能只保存了 raw_email 或只有 html_body，读取时补齐展示字段。
	normalizeStoredEmail(email)

	// 入库时已完成解码；读取路径不再做 base64/MIME/QP 嗅探。
	body := email.Body
	htmlBody := email.HTMLBody

	// 旧数据可能没有 html_body。仅当存储的头部明确声明为单 part 纯文本时，
	// 才把纯文本转换为展示用 HTML；HTML 内容不会经过 textToHTML。
	if htmlBody == "" && body != "" && declaredPlainText(email.Headers) {
		htmlBody = textToHTML(body)
	}

	// 清理发件人和收件人字段
	from := cleanEmailAddress(email.From)
	to := cleanEmailAddress(email.To)

	// 返回完整的邮件详情，包括头部信息
	response := gin.H{
		"id":          email.ID,
		"from":        from,                              // 发件人（已清理）
		"to":          to,                                // 收件人（已清理）
		"received_at": email.ReceivedAt,                  // 收件时间
		"created_at":  email.CreatedAt,                   // 创建时间
		"subject":     email.Subject,                     // 主题（入库时已解码）
		"body":        body,                              // 纯文本内容（入库时已解码）
		"html_body":   htmlBody,                          // HTML内容（仅用于详情查看）
		"headers":     email.Headers,                     // 邮件头部信息
	}

	c.JSON(http.StatusOK, response)
}

// declaredPlainText 根据入库头部判断旧数据是否为单 part 纯文本。
// 只读取声明的 content-type，不做内容嗅探。
func declaredPlainText(headersJSON string) bool {
	if headersJSON == "" {
		return false
	}
	var headers map[string]string
	if err := json.Unmarshal([]byte(headersJSON), &headers); err != nil {
		return false
	}
	contentType := headerValue(headers, "content-type")
	if contentType == "" {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	return mediaType == "text/plain"
}

// cleanEmailAddress 清理邮件地址，移除多余的格式
func cleanEmailAddress(address string) string {
	if address == "" {
		return ""
	}
	
	// 移除引号和尖括号，提取纯邮件地址
	// 例如: "lammy2021" <lammy2021@126.com> -> lammy2021@126.com
	re := regexp.MustCompile(`<([^>]+)>`)
	matches := re.FindStringSubmatch(address)
	if len(matches) > 1 {
		return matches[1]
	}
	
	// 移除引号
	address = strings.Trim(address, `"`)
	address = strings.TrimSpace(address)
	
	return address
}

// HealthCheck 健康检查端点
func (h *EmailHandler) HealthCheck(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status":  "ok",
		"message": "Email receiver service is running",
	})
}

// textToHTML 将纯文本转换为HTML格式
func textToHTML(text string) string {
	if text == "" {
		return ""
	}
	
	// 转义HTML特殊字符
	text = strings.ReplaceAll(text, "&", "&")
	text = strings.ReplaceAll(text, "<", "<")
	text = strings.ReplaceAll(text, ">", ">")
	text = strings.ReplaceAll(text, "\"", "&quot;")
	text = strings.ReplaceAll(text, "'", "&#39;")
	
	// 将换行符转换为<br>标签
	text = strings.ReplaceAll(text, "\r\n", "<br>")
	text = strings.ReplaceAll(text, "\n", "<br>")
	text = strings.ReplaceAll(text, "\r", "<br>")
	
	// 将多个空格转换为&nbsp;
	text = regexp.MustCompile(`  +`).ReplaceAllStringFunc(text, func(spaces string) string {
		result := ""
		for i := 0; i < len(spaces); i++ {
			if i == 0 {
				result += " "
			} else {
				result += "&nbsp;"
			}
		}
		return result
	})
	
	// 检测并转换URL为链接
	urlRegex := regexp.MustCompile(`https?://[^\s<>"]+`)
	text = urlRegex.ReplaceAllStringFunc(text, func(url string) string {
		return `<a href="` + url + `" target="_blank" rel="noopener noreferrer">` + url + `</a>`
	})
	
	// 检测并转换邮箱地址为链接
	emailRegex := regexp.MustCompile(`[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}`)
	text = emailRegex.ReplaceAllStringFunc(text, func(email string) string {
		return `<a href="mailto:` + email + `">` + email + `</a>`
	})
	
	// 包装在HTML结构中
	return `<div style="font-family: monospace; white-space: pre-wrap; word-wrap: break-word;">` + text + `</div>`
}