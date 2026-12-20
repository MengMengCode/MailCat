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

// AuthMiddleware 验证API令牌。只接受 Authorization: Bearer <token> 请求头，
// 不支持把令牌放在 URL query 中，避免令牌泄露到访问日志、Referer 和浏览器历史。
func (h *EmailHandler) AuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetHeader("Authorization") != "Bearer "+h.authToken {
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
			"error":   "Invalid request body",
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
			"error":   "Failed to save email",
			"details": err.Error(),
		})
		return
	}
	// 原始报文已经保存到数据库，不随接收响应回显：它可能接近请求上限，
	// 也可能包含附件等不应出现在调用方日志里的字节。
	email.RawEmail = ""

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
			"error":   "Failed to get emails",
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
		"from":        from,             // 发件人（已清理）
		"to":          to,               // 收件人（已清理）
		"received_at": email.ReceivedAt, // 收件时间
		"created_at":  email.CreatedAt,  // 创建时间
		"subject":     email.Subject,    // 主题（入库时已解码）
		"body":        body,             // 纯文本内容（入库时已解码）
		"html_body":   htmlBody,         // HTML内容（仅用于详情查看）
		"headers":     email.Headers,    // 邮件头部信息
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

// textLinkPattern 一次匹配一个 URL 或邮箱。URL 分支在前：URL 中的邮箱会随
// URL 整体匹配，不会被邮箱分支再次包一层链接。
var textLinkPattern = regexp.MustCompile(`https?://[^\s<>"']+|[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)

// textSpaceRun 匹配连续两个及以上空格，保留第一个空格，其余转为 &nbsp;。
var textSpaceRun = regexp.MustCompile(`  +`)

// htmlTextEscaper 在文本上下文和双引号属性上下文中转义 HTML 特殊字符。
// strings.NewReplacer 单遍替换，不会把生成的实体再次转义。
var htmlTextEscaper = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
	`"`, "&quot;",
	"'", "&#39;",
)

// textToHTML 将纯文本转换为HTML格式。先按文本/URL/邮箱切分原始纯文本，
// 再分别按文本上下文或属性上下文转义，不对已生成的 HTML 做二次正则替换。
func textToHTML(text string) string {
	if text == "" {
		return ""
	}

	var b strings.Builder
	b.WriteString(`<div style="font-family: monospace; white-space: pre-wrap; word-wrap: break-word;">`)

	for len(text) > 0 {
		match := textLinkPattern.FindStringIndex(text)
		if match == nil {
			b.WriteString(renderHTMLText(text))
			break
		}

		b.WriteString(renderHTMLText(text[:match[0]]))
		link := text[match[0]:match[1]]

		if isHTTPURL(link) {
			href, trailing := trimURLTrailingPunctuation(link)
			b.WriteString(`<a href="`)
			b.WriteString(htmlTextEscaper.Replace(href))
			b.WriteString(`" target="_blank" rel="noopener noreferrer">`)
			b.WriteString(htmlTextEscaper.Replace(href))
			b.WriteString(`</a>`)
			b.WriteString(renderHTMLText(trailing))
		} else {
			b.WriteString(`<a href="mailto:`)
			b.WriteString(htmlTextEscaper.Replace(link))
			b.WriteString(`">`)
			b.WriteString(htmlTextEscaper.Replace(link))
			b.WriteString(`</a>`)
		}

		text = text[match[1]:]
	}

	b.WriteString("</div>")
	return b.String()
}

func isHTTPURL(value string) bool {
	return strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://")
}

// trimURLTrailingPunctuation 把 URL 末尾的常见标点从链接中剥离：句号、逗号等
// 总是剥离；右括号只有在 URL 内没有对应左括号时才剥离，保留成对括号内的路径。
// 括号计数只统计一次，剥离时递减，避免对每个尾部字符重新扫描整个 URL。
func trimURLTrailingPunctuation(url string) (string, string) {
	if url == "" {
		return "", ""
	}
	var counts [256]int
	for i := 0; i < len(url); i++ {
		counts[url[i]]++
	}

	end := len(url)
	for end > 0 {
		c := url[end-1]
		switch c {
		case '.', ',', ';', ':', '!', '?', '\'', '"':
			counts[c]--
			end--
		case ')', ']', '}':
			var open byte
			switch c {
			case ')':
				open = '('
			case ']':
				open = '['
			default:
				open = '{'
			}
			if counts[c] > counts[open] {
				counts[c]--
				end--
			} else {
				return url[:end], url[end:]
			}
		default:
			return url[:end], url[end:]
		}
	}
	return url[:end], url[end:]
}

// renderHTMLText 转义文本上下文中的特殊字符，并保留现有的换行与连续空格展示。
func renderHTMLText(text string) string {
	if text == "" {
		return ""
	}

	rendered := htmlTextEscaper.Replace(text)
	rendered = strings.ReplaceAll(rendered, "\r\n", "\n")
	rendered = strings.ReplaceAll(rendered, "\r", "\n")
	rendered = strings.ReplaceAll(rendered, "\n", "<br>")
	return textSpaceRun.ReplaceAllStringFunc(rendered, func(spaces string) string {
		return " " + strings.Repeat("&nbsp;", len(spaces)-1)
	})
}
