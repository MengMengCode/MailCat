package handlers

import (
	"fmt"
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

// decodeEmailRequest 在接收边界完成唯一一次解码。之后写入数据库的
// subject/body/html_body 均为解码后的内容，读取路径不得再依据 CTE 或内容特征
// 做第二次解码。解析或解码失败时返回 error，由调用方拒绝接收。
func decodeEmailRequest(req *models.EmailRequest) error {
	req.Subject = utils.DecodeHeader(req.Subject)
	req.From = utils.DecodeHeader(req.From)
	req.To = utils.DecodeHeader(req.To)

	// TrimSpace 只用于判断 raw 是否为空；传给解析器的必须是原始报文，
	// 否则正文首尾的空白会丢失。
	if strings.TrimSpace(req.RawEmail) != "" {
		parsed, err := parseRawEmail(req.RawEmail)
		if err != nil {
			return fmt.Errorf("parse raw email: %w", err)
		}
		if parsed.Subject != "" {
			req.Subject = parsed.Subject
		}
		if parsed.From != "" && req.From == "" {
			req.From = parsed.From
		}
		if parsed.To != "" && req.To == "" {
			req.To = parsed.To
		}
		applyParsedBody(req, parsed)
		return nil
	}

	// 没有 raw MIME 时（非 Worker 客户端），仅按声明解码，不做内容嗅探。
	contentType := headerValue(req.Headers, "content-type")
	mediaType := ""
	if contentType != "" {
		parsedType, _, err := mime.ParseMediaType(contentType)
		if err != nil {
			return fmt.Errorf("parse content-type %q: %w", contentType, err)
		}
		mediaType = parsedType
	}
	encoding := headerValue(req.Headers, "content-transfer-encoding")

	if encoding != "" && !strings.HasPrefix(mediaType, "multipart/") {
		decoded, err := decodeOrKeep(req.Body, encoding)
		if err != nil {
			return fmt.Errorf("decode body: %w", err)
		}
		req.Body = decoded

		decoded, err = decodeOrKeep(req.HTMLBody, encoding)
		if err != nil {
			return fmt.Errorf("decode html body: %w", err)
		}
		req.HTMLBody = decoded
	}

	// content-type: text/html 且只提供了 body 时，解码后的内容同时属于
	// html_body 与 body：列表/详情 API 的正文不能为空，且 HTML 绝不进入 textToHTML。
	if mediaType == "text/html" && req.HTMLBody == "" && strings.TrimSpace(req.Body) != "" {
		req.HTMLBody = req.Body
	}

	if req.Body == "" && req.HTMLBody != "" {
		req.Body = req.HTMLBody
	}

	if req.HTMLBody == "" && req.Body != "" && (mediaType == "" || mediaType == "text/plain") {
		req.HTMLBody = textToHTML(req.Body)
	}

	return nil
}

// applyParsedBody 采用 raw MIME 解析出的正文。raw 是权威来源：只要有正文 part，
// 就覆盖客户端提交的 body/html_body；只有完全没有正文时才保留客户端内容。
func applyParsedBody(req *models.EmailRequest, parsed *decodedEmail) {
	if parsed.TextBody != "" || parsed.HTMLBody != "" {
		req.Body = parsed.TextBody
		req.HTMLBody = parsed.HTMLBody
		// 没有 text part 时用 HTML 作为正文，保证列表/详情 API 的 content/body 非空。
		if req.Body == "" {
			req.Body = parsed.HTMLBody
		}
	}
	if req.HTMLBody == "" && req.Body != "" {
		req.HTMLBody = textToHTML(req.Body)
	}
}

// decodeOrKeep 按声明的 Content-Transfer-Encoding 解码。空内容没有可解码的数据，
// 直接返回，避免为空的 part 引入错误。
func decodeOrKeep(content, encoding string) (string, error) {
	if content == "" || strings.TrimSpace(encoding) == "" {
		return content, nil
	}
	return utils.DecodeTransferEncoding(content, encoding)
}

// parseRawEmail 解析完整 MIME 邮件：外层头 + 递归 multipart + 每个 part 自己的 CTE。
// MIME 解析或声明的编码解码失败都返回 error，不得静默降级为原文。
func parseRawEmail(raw string) (*decodedEmail, error) {
	msg, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("read message: %w", err)
	}

	parsed := &decodedEmail{
		Subject: utils.DecodeHeader(msg.Header.Get("Subject")),
		From:    utils.DecodeHeader(msg.Header.Get("From")),
		To:      utils.DecodeHeader(msg.Header.Get("To")),
	}

	contentType := msg.Header.Get("Content-Type")
	if contentType == "" {
		// 缺失 Content-Type 时按 RFC 5322 默认的单 part 纯文本处理。
		body, err := io.ReadAll(msg.Body)
		if err != nil {
			return nil, fmt.Errorf("read body: %w", err)
		}
		decoded, err := decodeOrKeep(string(body), msg.Header.Get("Content-Transfer-Encoding"))
		if err != nil {
			return nil, fmt.Errorf("decode body: %w", err)
		}
		parsed.TextBody = decoded
		return parsed, nil
	}

	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, fmt.Errorf("parse content-type %q: %w", contentType, err)
	}

	if strings.HasPrefix(mediaType, "multipart/") {
		if err := walkMultipart(msg.Body, params["boundary"], parsed); err != nil {
			return nil, err
		}
		return parsed, nil
	}

	body, err := io.ReadAll(msg.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	decoded, err := decodeOrKeep(string(body), msg.Header.Get("Content-Transfer-Encoding"))
	if err != nil {
		return nil, fmt.Errorf("decode body: %w", err)
	}
	if mediaType == "text/html" {
		parsed.HTMLBody = decoded
	} else {
		parsed.TextBody = decoded
	}

	return parsed, nil
}

// walkMultipart 递归遍历 multipart。每个 part 只按自己的 CTE 解码；
// 外层 CTE 不适用于 multipart 的子 part。缺 boundary、缺少 closing boundary、
// part 截断或解码失败都返回 error。
func walkMultipart(reader io.Reader, boundary string, parsed *decodedEmail) error {
	if boundary == "" {
		return fmt.Errorf("multipart missing boundary")
	}

	multipartReader := multipart.NewReader(reader, boundary)
	for {
		part, err := multipartReader.NextPart()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read multipart: %w", err)
		}

		contentType := part.Header.Get("Content-Type")
		partType := "text/plain" // 无 Content-Type 的 part 按默认纯文本处理
		var partParams map[string]string
		if contentType != "" {
			parsedType, params, parseErr := mime.ParseMediaType(contentType)
			if parseErr != nil {
				part.Close()
				return fmt.Errorf("parse part content-type %q: %w", contentType, parseErr)
			}
			partType, partParams = parsedType, params
		}

		if isAttachment(part.Header.Get("Content-Disposition")) {
			part.Close()
			continue
		}
		if strings.HasPrefix(partType, "multipart/") {
			err := walkMultipart(part, partParams["boundary"], parsed)
			part.Close()
			if err != nil {
				return err
			}
			continue
		}

		data, readErr := io.ReadAll(part)
		part.Close()
		if readErr != nil {
			return fmt.Errorf("read part: %w", readErr)
		}

		decoded, err := decodeOrKeep(string(data), part.Header.Get("Content-Transfer-Encoding"))
		if err != nil {
			return fmt.Errorf("decode part: %w", err)
		}

		switch partType {
		case "text/html":
			setBodyCandidate(&parsed.HTMLBody, decoded)
		case "text/plain":
			setBodyCandidate(&parsed.TextBody, decoded)
		}
	}
}

// setBodyCandidate 为同类 part 选择正文：优先保留非空白内容，但只有空白内容时
// 也必须保留，纯空白正文同样是正文。
func setBodyCandidate(dst *string, value string) {
	if *dst == "" || (strings.TrimSpace(*dst) == "" && strings.TrimSpace(value) != "") {
		*dst = value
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

// normalizeStoredEmail 在读取路径补齐历史行缺失的正文，供列表、详情、管理端列表共用。
// raw MIME 只在 body 或 html_body 缺失时解析，且只填充空字段：已存储的内容
// 绝不再次应用 CTE 或做编码嗅探，避免二次解码；解析失败时保持原样。
func normalizeStoredEmail(email *models.Email) {
	if (email.Body == "" || email.HTMLBody == "") && strings.TrimSpace(email.RawEmail) != "" {
		parsed, err := parseRawEmail(email.RawEmail)
		if err != nil {
			// 历史行可能保存了损坏或不完整的 raw；保持原样，避免整个列表/详情请求失败，
			// 也不基于损坏的 raw 生成展示 HTML。
		} else {
			if email.Body == "" {
				email.Body = parsed.TextBody
			}
			if email.HTMLBody == "" {
				email.HTMLBody = parsed.HTMLBody
			}
			if email.Subject == "" {
				email.Subject = parsed.Subject
			}
			// 历史行只有纯文本正文时补一个展示用 HTML；raw 没有 text part
			// （只有附件或只有 HTML）时不能把未知来源的 body 当纯文本包装。
			if email.HTMLBody == "" && email.Body != "" && parsed.TextBody != "" {
				email.HTMLBody = textToHTML(email.Body)
			}
		}
	}

	if email.Body == "" && email.HTMLBody != "" {
		email.Body = email.HTMLBody
	}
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
