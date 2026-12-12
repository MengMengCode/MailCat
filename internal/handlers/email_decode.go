package handlers

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/transform"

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
	if err := decodeRawEmailTransport(req); err != nil {
		return err
	}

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
	var params map[string]string
	if contentType != "" {
		parsedType, parsedParams, err := mime.ParseMediaType(contentType)
		if err != nil {
			return fmt.Errorf("parse content-type %q: %w", contentType, err)
		}
		mediaType, params = parsedType, parsedParams
	}

	isMultipart := strings.HasPrefix(mediaType, "multipart/")

	// 附件和非文本单 part 不是正文，不能进入 body/html_body，也不能经过
	// textToHTML。multipart 只是容器而不是二进制正文：没有 raw 时保留客户端
	// 提交的结构化字段，外层 CTE/charset 也不适用于这些字段。
	if isAttachment(headerValue(req.Headers, "content-disposition")) ||
		(mediaType != "" && !isMultipart && !strings.HasPrefix(mediaType, "text/")) {
		req.Body = ""
		req.HTMLBody = ""
		return nil
	}

	if !isMultipart {
		encoding := headerValue(req.Headers, "content-transfer-encoding")
		if encoding != "" {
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

		// 非 raw 的文本单 part 与 raw text part 走同一套 charset 转换与校验。
		if isTextBodyType(mediaType) {
			decoded, err := decodeCharset(req.Body, params["charset"])
			if err != nil {
				return fmt.Errorf("decode body charset: %w", err)
			}
			req.Body = decoded

			decoded, err = decodeCharset(req.HTMLBody, params["charset"])
			if err != nil {
				return fmt.Errorf("decode html body charset: %w", err)
			}
			req.HTMLBody = decoded
		}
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

// decodeRawEmailTransport 把 Worker 以 base64 上传的原始字节还原为字符串。
// Go 字符串可保存任意字节，因此后续 MIME 解析和入库都不会丢字节；同时保留了
// 旧的 raw_email 字段：新 Worker 只发送 raw_email_base64，旧客户端仍可发送 raw_email。
func decodeRawEmailTransport(req *models.EmailRequest) error {
	if strings.TrimSpace(req.RawEmailBase64) == "" {
		return nil
	}

	encoding := strings.ToLower(strings.TrimSpace(req.RawEmailEncoding))
	if encoding != "" && encoding != "base64" {
		return fmt.Errorf("unsupported raw_email_encoding %q", req.RawEmailEncoding)
	}

	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.RawEmailBase64))
	if err != nil {
		return fmt.Errorf("decode raw_email_base64: %w", err)
	}
	req.RawEmail = string(decoded)
	return nil
}

// applyParsedBody 采用 raw MIME 解析出的正文。raw 是权威来源：解析成功后总是用
// 解析结果覆盖客户端提交的 body/html_body。这样附件-only 或非文本邮件不会残留
// 客户端字段，也不会把二进制内容当正文。
func applyParsedBody(req *models.EmailRequest, parsed *decodedEmail) {
	req.Body = parsed.TextBody
	req.HTMLBody = parsed.HTMLBody
	// 没有 text part 时用 HTML 作为正文，保证列表/详情 API 的 content/body 非空。
	if req.Body == "" {
		req.Body = parsed.HTMLBody
	}
	// 仅纯文本 part 需要生成展示用 HTML；HTML part 绝不进入 textToHTML。
	if req.HTMLBody == "" && req.Body != "" && parsed.TextBody != "" {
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
// 每个文本 part 在 CTE 解码后再按自己的 charset 转为 UTF-8；MIME 解析、声明的
// 编码或字符集解码失败都返回 error，不得静默降级为原文。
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
		if isAttachment(msg.Header.Get("Content-Disposition")) {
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
		parsed.TextBody = decoded
		return parsed, nil
	}

	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, fmt.Errorf("parse content-type %q: %w", contentType, err)
	}

	// 顶层 multipart 自身声明为附件时，整棵 MIME 树都是附件内容：
	// 只保存元数据/raw，不读取也不解析其子 part。
	if isAttachment(msg.Header.Get("Content-Disposition")) {
		return parsed, nil
	}

	if strings.HasPrefix(mediaType, "multipart/") {
		if err := walkMultipart(msg.Body, params["boundary"], parsed); err != nil {
			return nil, err
		}
		return parsed, nil
	}

	// 单 part 非文本 part 只保存元数据/raw，不生成正文。
	if !isTextBodyType(mediaType) {
		return parsed, nil
	}

	body, err := io.ReadAll(msg.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	decoded, err := decodeTextPart(body, msg.Header.Get("Content-Transfer-Encoding"), params["charset"])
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

// walkMultipart 递归遍历 multipart。每个 part 只按自己的 CTE 解码，再按自己的
// charset 转换；外层 CTE 不适用于 multipart 的子 part。缺 boundary、缺少 closing
// boundary、part 截断或解码失败都返回 error。附件（包括嵌套 multipart 附件）
// 整棵子树跳过。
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
		if !isTextBodyType(partType) {
			part.Close()
			continue
		}

		data, readErr := io.ReadAll(part)
		part.Close()
		if readErr != nil {
			return fmt.Errorf("read part: %w", readErr)
		}

		decoded, err := decodeTextPart(data, part.Header.Get("Content-Transfer-Encoding"), partParams["charset"])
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

// isTextBodyType 只有 text/plain 和 text/html 会作为正文；其他 text/*（如
// text/calendar）与非 text/* 一样不进入 body/html_body。
func isTextBodyType(mediaType string) bool {
	return mediaType == "text/plain" || mediaType == "text/html"
}

// decodeTextPart 先按 part 自己的 Content-Transfer-Encoding 解码，再按声明的
// charset 转为 UTF-8。charset 缺省时保持字节不变；未知 charset 返回 error。
func decodeTextPart(data []byte, encoding, charsetLabel string) (string, error) {
	decoded, err := decodeOrKeep(string(data), encoding)
	if err != nil {
		return "", err
	}
	return decodeCharset(decoded, charsetLabel)
}

// decodeCharset 按 MIME charset 标签把字节转为 UTF-8，并校验输入确实能被该
// 字符集无损表示。UTF-8 用 utf8.ValidString 校验；US-ASCII 要求所有字节
// < 0x80。其他编码在 x/text 中把非法或截断的字节替换为 U+FFFD 且不返回错误
// （见 encoding/simplifiedchinese/gbk.go），因此解码结果不含 U+FFFD 即可证明
// 输入有效；合法的非双射映射（如 GBK 的 0xA2E3/0xA3A0、GB18030 的 0x80）
// 解码后不是 U+FFFD，不受影响。
//
// 解码结果含 U+FFFD 时，需要区分“非法字节的替换”和“字符集本身把 U+FFFD
// 编码成的字节序列”（如 GB18030 的 84 31 A4 37）。后者是合法输入，不能因
// 为同时存在其他非规范映射就整体拒绝。这里按序列逐个核对。
func decodeCharset(content, charsetLabel string) (string, error) {
	label := strings.TrimSpace(charsetLabel)
	if label == "" {
		return content, nil
	}

	switch strings.ToLower(strings.ReplaceAll(label, "_", "-")) {
	case "utf-8", "utf8":
		if !utf8.ValidString(content) {
			return "", fmt.Errorf("invalid UTF-8 bytes for charset %q", label)
		}
		return content, nil
	case "us-ascii", "ascii":
		for i := 0; i < len(content); i++ {
			if content[i] >= utf8.RuneSelf {
				return "", fmt.Errorf("invalid US-ASCII byte 0x%02x at offset %d", content[i], i)
			}
		}
		return content, nil
	}

	// 与 charset.NewReaderLabel 使用同一套 WHATWG label；这里直接取原始
	// Encoding，避免 x/net 的 HTMLEscapeUnsupported 把不可编码的 rune
	// 转成 HTML 转义序列而掩盖错误。
	enc, err := htmlindex.Get(label)
	if err != nil {
		return "", fmt.Errorf("unsupported charset %q: %w", label, err)
	}
	// WHATWG 把 iso-2022-cn、hz-gb-2312 等未实现的标签映射为 replacement，
	// 解码结果只有 U+FFFD，没有可用的文本表示，按不支持的字符集拒绝。
	if enc == encoding.Replacement {
		return "", fmt.Errorf("unsupported charset %q", label)
	}
	decoded, err := enc.NewDecoder().String(content)
	if err != nil {
		return "", fmt.Errorf("convert charset %q: %w", label, err)
	}
	if !strings.ContainsRune(decoded, utf8.RuneError) {
		return decoded, nil
	}

	// 能编码 U+FFFD 的 WHATWG 字符集只有 GB18030 与 UTF-16，二者都是无状态
	// 编码且序列最长 4 字节；其他字符集无法表示 U+FFFD，任何 U+FFFD 都来自
	// 非法字节。因此下面按长度逐个尝试前缀是安全的，也只会处理包含 U+FFFD
	// 的输入。
	replacement, err := enc.NewEncoder().Bytes([]byte(string(utf8.RuneError)))
	if err != nil || !validReplacementSequences([]byte(content), enc, replacement) {
		return "", fmt.Errorf("content is not valid %q", label)
	}
	return decoded, nil
}

// validReplacementSequences 逐个识别 content 的编码序列：每个位置取第一个
// 恰好解出一个 rune 的前缀作为该位置的序列；解出 U+FFFD 时，只有原始字节
// 正是该字符集对 U+FFFD 的规范编码才算合法，否则就是非法或截断字节。
// 每个位置最多尝试 4 个前缀，因此整体是线性的。
func validReplacementSequences(content []byte, enc encoding.Encoding, replacement []byte) bool {
	dec := enc.NewDecoder()
	dst := make([]byte, utf8.UTFMax)
	for pos := 0; pos < len(content); {
		consumed := 0
		for size := 1; size <= 4 && pos+size <= len(content); size++ {
			dec.Reset()
			nDst, _, err := dec.Transform(dst, content[pos:pos+size], true)
			if err != nil && err != transform.ErrShortDst {
				continue
			}
			out := dst[:nDst]
			if utf8.RuneCount(out) != 1 {
				continue
			}
			r, _ := utf8.DecodeRune(out)
			if r == utf8.RuneError && !bytes.Equal(content[pos:pos+size], replacement) {
				continue
			}
			consumed = size
			break
		}
		if consumed == 0 {
			return false
		}
		pos += consumed
	}
	return true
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
			// 历史行可能保存了损坏或不完整的 raw，或声明了未知 charset；保持原样，
			// 避免整个列表/详情请求失败，也不基于无法解析的 raw 生成展示 HTML。
			log.Printf("normalizeStoredEmail: parse raw email %d: %v", email.ID, err)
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
