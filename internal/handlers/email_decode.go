package handlers

import (
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"

	"mailcat/internal/models"
	"mailcat/internal/utils"
)

// decodedEmail 保存一次解码后得到的邮件字段。
type decodedEmail struct {
	Subject  string
	From     string
	To       string
	TextBody string
	HTMLBody string
}

// decodeEmailRequest 在接收边界完成解码。之后写入数据库的 subject/body/html_body
// 均为解码后的内容，读取路径不得再依据 CTE 或内容特征做第二次解码。
func decodeEmailRequest(req *models.EmailRequest) {
	req.Subject = utils.DecodeHeader(req.Subject)
	req.From = utils.DecodeHeader(req.From)
	req.To = utils.DecodeHeader(req.To)

	if raw := strings.TrimSpace(req.RawEmail); raw != "" {
		if parsed, err := parseRawEmail(raw); err == nil {
			if parsed.Subject != "" {
				req.Subject = parsed.Subject
			}
			if parsed.From != "" && req.From == "" {
				req.From = parsed.From
			}
			if parsed.To != "" && req.To == "" {
				req.To = parsed.To
			}
			// raw MIME 是权威来源；只有它完全没有正文时才保留客户端提供的正文。
			if parsed.TextBody != "" || parsed.HTMLBody != "" {
				req.Body = parsed.TextBody
				req.HTMLBody = parsed.HTMLBody
			}
			if req.HTMLBody == "" && req.Body != "" {
				req.HTMLBody = textToHTML(req.Body)
			}
			return
		}
	}

	// 没有 raw MIME 时（非 Worker 客户端），仅按声明解码，不做内容嗅探。
	contentType := headerValue(req.Headers, "content-type")
	mediaType, _, _ := mime.ParseMediaType(contentType)
	encoding := headerValue(req.Headers, "content-transfer-encoding")

	if encoding != "" && !strings.HasPrefix(mediaType, "multipart/") {
		req.Body = decodeOrKeep(req.Body, encoding)
		req.HTMLBody = decodeOrKeep(req.HTMLBody, encoding)
	}

	// content-type: text/html 且只提供了 body 时，解码后的内容属于 html_body。
	if mediaType == "text/html" && req.HTMLBody == "" && strings.TrimSpace(req.Body) != "" {
		req.HTMLBody = req.Body
		req.Body = ""
	}

	if req.HTMLBody == "" && req.Body != "" && (mediaType == "" || mediaType == "text/plain") {
		req.HTMLBody = textToHTML(req.Body)
	}
}

func decodeOrKeep(content, encoding string) string {
	if content == "" {
		return content
	}
	decoded, err := utils.DecodeTransferEncoding(content, encoding)
	if err != nil {
		return content
	}
	return decoded
}

// parseRawEmail 解析完整 MIME 邮件：外层头 + 递归 multipart + 每个 part 自己的 CTE。
func parseRawEmail(raw string) (*decodedEmail, error) {
	msg, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		return nil, err
	}

	parsed := &decodedEmail{
		Subject: utils.DecodeHeader(msg.Header.Get("Subject")),
		From:    utils.DecodeHeader(msg.Header.Get("From")),
		To:      utils.DecodeHeader(msg.Header.Get("To")),
	}

	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		// 缺失或无法解析 Content-Type 时按单 part 纯文本处理（RFC 5322 默认）。
		body, readErr := io.ReadAll(msg.Body)
		if readErr != nil {
			return nil, readErr
		}
		parsed.TextBody = decodeOrKeep(string(body), msg.Header.Get("Content-Transfer-Encoding"))
		return parsed, nil
	}

	if strings.HasPrefix(mediaType, "multipart/") {
		walkMultipart(msg.Body, params["boundary"], parsed)
		return parsed, nil
	}

	body, err := io.ReadAll(msg.Body)
	if err != nil {
		return nil, err
	}
	decoded := decodeOrKeep(string(body), msg.Header.Get("Content-Transfer-Encoding"))
	if mediaType == "text/html" {
		parsed.HTMLBody = decoded
	} else {
		parsed.TextBody = decoded
	}

	return parsed, nil
}

// walkMultipart 递归遍历 multipart。每个 part 只按自己的 CTE 解码；
// 外层 CTE 不适用于 multipart 的子 part。
func walkMultipart(reader io.Reader, boundary string, parsed *decodedEmail) {
	if boundary == "" {
		return
	}

	multipartReader := multipart.NewReader(reader, boundary)
	for {
		part, err := multipartReader.NextPart()
		if err == io.EOF {
			return
		}
		if err != nil {
			return
		}

		partType, partParams, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if isAttachment(part.Header.Get("Content-Disposition")) {
			part.Close()
			continue
		}
		if strings.HasPrefix(partType, "multipart/") {
			walkMultipart(part, partParams["boundary"], parsed)
			part.Close()
			continue
		}

		data, readErr := io.ReadAll(part)
		part.Close()
		if readErr != nil {
			continue
		}

		decoded := decodeOrKeep(string(data), part.Header.Get("Content-Transfer-Encoding"))
		if strings.TrimSpace(decoded) == "" {
			continue
		}

		switch partType {
		case "text/html":
			if parsed.HTMLBody == "" {
				parsed.HTMLBody = decoded
			}
		case "text/plain", "":
			if parsed.TextBody == "" {
				parsed.TextBody = decoded
			}
		}
	}
}

func isAttachment(disposition string) bool {
	if disposition == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(disposition)
	if err != nil {
		return false
	}
	return strings.EqualFold(mediaType, "attachment")
}

// headerValue 不区分大小写地查找邮件头。
func headerValue(headers map[string]string, name string) string {
	if value, ok := headers[name]; ok {
		return value
	}
	for key, value := range headers {
		if strings.EqualFold(key, name) {
			return value
		}
	}
	return ""
}
