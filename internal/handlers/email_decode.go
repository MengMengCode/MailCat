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
	"golang.org/x/text/encoding/unicode"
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
	// textBlank/htmlBlank 缓存当前候选是否为空白，避免每读到一个 part 都
	// 重新扫描已保留的大正文。
	textBlank bool
	htmlBlank bool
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

	// 没有 raw MIME 时（结构化客户端），body/html_body 已经是解码后的 Unicode
	// 文本：JSON 字符串本身必须是有效 UTF-8，原始邮件 headers 里的 CTE/charset
	// 不适用于这两个字段。需要按原始邮件解码的客户端应发送 raw_email 或
	// raw_email_base64，服务端不再对结构化字段做任何猜测。附件/非文本过滤与
	// multipart 容器字段保留见下。
	contentType := headerValue(req.Headers, "content-type")
	mediaType := ""
	if contentType != "" {
		parsedType, _, err := mime.ParseMediaType(contentType)
		if err != nil {
			return fmt.Errorf("parse content-type %q: %w", contentType, err)
		}
		mediaType = parsedType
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
		if err := walkMultipart(msg.Body, mediaType, params["boundary"], params["start"], 1, &multipartBudget{}, parsed); err != nil {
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

// 嵌套深度与 part 总数上限：防止恶意构造的多层 multipart 让解析成本随深度平方
// 增长（每一层都会重新扫描父 reader 的边界），也避免单个请求出现无限多个 part。
const (
	maxMultipartDepth = 32
	maxMultipartParts = 1000
)

// multipartBudget 在一次顶层解析内跨嵌套层级共享，累计 part 总数。
type multipartBudget struct {
	parts int
}

func (b *multipartBudget) count() error {
	b.parts++
	if b.parts > maxMultipartParts {
		return fmt.Errorf("multipart has more than %d parts", maxMultipartParts)
	}
	return nil
}

// walkMultipart 递归遍历 multipart。每个 part 只按自己的 CTE 解码，再按自己的
// charset 转换；外层 CTE 不适用于 multipart 的子 part。缺 boundary、缺少 closing
// boundary、part 截断或解码失败都返回 error。附件（包括嵌套 multipart 附件）
// 整棵子树跳过。嵌套深度超过 maxMultipartDepth、累计 part 数超过
// maxMultipartParts 时返回 error。
//
// multipart/related 按 start 参数选择的根 part 作为正文来源：start 与某个直接
// 子 part 的 Content-ID 匹配时使用该 part（子 part 是 multipart 时使用其递归
// 结果），没有 start 时取第一个子 part；声明了 start 但找不到匹配时同样回退到
// 第一个子 part。根的身份只由 start/Content-ID 决定，与它能否作为正文展示无关：
// 命中的根若是附件或非文本 part，正文保持为空，绝不回退到资源子 part。
func walkMultipart(reader io.Reader, mediaType, boundary, start string, depth int, budget *multipartBudget, parsed *decodedEmail) error {
	if depth > maxMultipartDepth {
		return fmt.Errorf("multipart nesting deeper than %d levels", maxMultipartDepth)
	}
	if boundary == "" {
		return fmt.Errorf("multipart missing boundary")
	}

	isRelated := mediaType == "multipart/related"
	startID := normalizeContentID(start)
	var first, root *decodedEmail

	multipartReader := multipart.NewReader(reader, boundary)
	for {
		part, err := multipartReader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read multipart: %w", err)
		}
		if err := budget.count(); err != nil {
			part.Close()
			return err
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
		contentID := normalizeContentID(part.Header.Get("Content-ID"))

		partResult, err := decodeMultipartPart(part, partType, partParams, depth, budget)
		part.Close()
		if err != nil {
			return err
		}

		if !isRelated {
			mergeBody(parsed, partResult)
			continue
		}
		if first == nil {
			first = partResult
		}
		if root == nil && startID != "" && contentID == startID {
			root = partResult
		}
	}

	if isRelated {
		chosen := root
		if chosen == nil {
			chosen = first
		}
		if chosen != nil {
			mergeBody(parsed, chosen)
		}
	}
	return nil
}

// decodeMultipartPart 把单个 part 解码成候选正文；附件、非文本 part 返回空结果，
// 嵌套 multipart 用其自己的 boundary/start 递归处理。
func decodeMultipartPart(part *multipart.Part, partType string, partParams map[string]string, depth int, budget *multipartBudget) (*decodedEmail, error) {
	result := &decodedEmail{}
	if isAttachment(part.Header.Get("Content-Disposition")) {
		return result, nil
	}
	if strings.HasPrefix(partType, "multipart/") {
		if err := walkMultipart(part, partType, partParams["boundary"], partParams["start"], depth+1, budget, result); err != nil {
			return nil, err
		}
		return result, nil
	}
	if !isTextBodyType(partType) {
		return result, nil
	}

	data, err := io.ReadAll(part)
	if err != nil {
		return nil, fmt.Errorf("read part: %w", err)
	}
	decoded, err := decodeTextPart(data, part.Header.Get("Content-Transfer-Encoding"), partParams["charset"])
	if err != nil {
		return nil, fmt.Errorf("decode part: %w", err)
	}

	if partType == "text/html" {
		result.HTMLBody = decoded
	} else {
		result.TextBody = decoded
	}
	return result, nil
}

// mergeBody 把一个 part 的结果并入目标：同类正文优先保留非空白内容，只有空白
// 内容时也保留。空字符串视为没有候选。
func mergeBody(dst, src *decodedEmail) {
	if src.TextBody != "" {
		selectBody(&dst.TextBody, &dst.textBlank, src.TextBody)
	}
	if src.HTMLBody != "" {
		selectBody(&dst.HTMLBody, &dst.htmlBlank, src.HTMLBody)
	}
}

// normalizeContentID 去掉 Content-ID/start 参数可选的两侧尖括号与空白。
func normalizeContentID(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "<") && strings.HasSuffix(value, ">") {
		value = strings.TrimSpace(value[1 : len(value)-1])
	}
	return value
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
// < 0x80；UTF-16 按 RFC 2781 用 BOM 决定字节序并消费 BOM，无 BOM 时使用
// 默认大端。其他编码在 x/text 中把非法或截断的字节替换为 U+FFFD 且不返回
// 错误（见 encoding/simplifiedchinese/gbk.go），因此解码结果不含 U+FFFD
// 通常说明输入有效；但这不是充分条件：ISO-2022-JP 解码器会把区点中越界的
// 第二字节映射到相邻区点而不产生 U+FFFD，所以该标签先做结构校验。
//
// 解码结果含 U+FFFD 时，需要区分“非法字节的替换”和“字符集本身把 U+FFFD
// 编码成的字节序列”（如 GB18030 的 84 31 A4 37）。后者是合法输入，不能因
// 为同时存在其他非规范映射就整体拒绝。这里按序列逐个核对。
func decodeCharset(content, charsetLabel string) (string, error) {
	label := strings.TrimSpace(charsetLabel)
	if label == "" {
		return content, nil
	}

	normalized := strings.ToLower(strings.ReplaceAll(label, "_", "-"))
	switch normalized {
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
	case "iso-2022-jp", "csiso2022jp":
		// x/text 在该标签下会把 JIS 区点的越界第二字节（如 0x7F）映射到
		// 相邻区点且不报错，必须在解码前按 RFC 1468 的状态机校验。
		// 同时修正换行处理：见 normalizeISO2022JP。
		fixed, err := normalizeISO2022JP([]byte(content))
		if err != nil {
			return "", fmt.Errorf("content is not valid %q: %w", label, err)
		}
		content = string(fixed)
	}

	// UTF-16/UTF-16LE/BE：utf-16 与常见别名 utf16 按 RFC 2781 由 BOM 决定
	// 字节序；在 htmlindex 之前处理，避免 utf16 这类不在 WHATWG 列表里的
	// 标签被当成未知字符集拒绝。
	var (
		enc encoding.Encoding
		err error
	)
	if normalized == "utf-16" || normalized == "utf16" {
		enc, content = utf16BOMEncoding(content)
	} else {
		// 常见但不在 WHATWG 标签表里的系统别名（如 cp936、cp950）映射到
		// 同一套编码；其余标签仍按 htmlindex 的 WHATWG 列表解析。
		lookup := label
		switch normalized {
		case "cp936":
			lookup = "gbk"
		case "cp950":
			lookup = "big5"
		}
		// 与 charset.NewReaderLabel 使用同一套 WHATWG label；这里直接取原始
		// Encoding，避免 x/net 的 HTMLEscapeUnsupported 把不可编码的 rune
		// 转成 HTML 转义序列而掩盖错误。
		enc, err = htmlindex.Get(lookup)
		if err != nil {
			return "", fmt.Errorf("unsupported charset %q: %w", label, err)
		}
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

// utf16BOMEncoding 按 RFC 2781 为 MIME 的 UTF-16 标签选择字节序：BOM 决定
// 字节序并在转换前消费；没有 BOM 时使用默认大端。
func utf16BOMEncoding(content string) (encoding.Encoding, string) {
	data := []byte(content)
	endianness := unicode.BigEndian
	switch {
	case len(data) >= 2 && data[0] == 0xFE && data[1] == 0xFF:
		data = data[2:]
	case len(data) >= 2 && data[0] == 0xFF && data[1] == 0xFE:
		endianness = unicode.LittleEndian
		data = data[2:]
	}
	return unicode.UTF16(endianness, unicode.IgnoreBOM), string(data)
}

// normalizeISO2022JP 按 RFC 1468 的状态机校验 ISO-2022-JP 字节序列，并返回
// 供 x/text 解码器使用的等价序列：
//   - 校验 JIS 区点字节对（x/text 会把越界第二字节静默映射到相邻区点）；
//   - JIS 状态下换行回到 ASCII（与解码器在 LF 处的复位行为一致）；片假名
//     状态下换行同样回到 ASCII。遇到行尾时先补 ESC ( B 再输出行尾字节：
//     x/text 能识别 LF 但会把 CR 当作双字节首字节，直接交给它会让 CRLF
//     邮件在 CR 处解码出错。
//
// 超出范围的字节、截断的转义序列、截断的双字节对、未知转义和 8-bit 字节都返回 error。
func normalizeISO2022JP(content []byte) ([]byte, error) {
	const (
		asciiState = iota
		katakanaState
		jis0208State
		jis0212State
	)
	const asciiEscape = "\x1b(B"
	state := asciiState
	out := make([]byte, 0, len(content))
	for i := 0; i < len(content); {
		c0 := content[i]
		if c0 >= utf8.RuneSelf {
			return nil, fmt.Errorf("invalid byte 0x%02x at offset %d", c0, i)
		}
		if c0 == 0x1B {
			if i+2 >= len(content) {
				return nil, fmt.Errorf("truncated escape sequence at offset %d", i)
			}
			c1, c2 := content[i+1], content[i+2]
			switch {
			case c1 == '$' && (c2 == '@' || c2 == 'B'):
				state = jis0208State
				out = append(out, content[i:i+3]...)
				i += 3
			case c1 == '$' && c2 == '(':
				if i+3 >= len(content) || content[i+3] != 'D' {
					return nil, fmt.Errorf("invalid escape sequence at offset %d", i)
				}
				state = jis0212State
				out = append(out, content[i:i+4]...)
				i += 4
			case c1 == '(' && (c2 == 'B' || c2 == 'J' || c2 == 'I'):
				if c2 == 'I' {
					state = katakanaState
				} else {
					state = asciiState
				}
				out = append(out, content[i:i+3]...)
				i += 3
			default:
				return nil, fmt.Errorf("invalid escape sequence at offset %d", i)
			}
			continue
		}

		// 行尾处理：JIS/片假名状态下回到 ASCII，先补 ESC ( B 再原样输出行尾，
		// 避免 CR 被解码器当成双字节首字节。
		if state != asciiState && (c0 == '\r' || c0 == '\n') {
			lineEndLen := 1
			if c0 == '\r' && i+1 < len(content) && content[i+1] == '\n' {
				lineEndLen = 2
			}
			out = append(out, asciiEscape...)
			out = append(out, content[i:i+lineEndLen]...)
			state = asciiState
			i += lineEndLen
			continue
		}

		switch state {
		case asciiState:
			out = append(out, c0)
			i++
		case katakanaState:
			if c0 < 0x21 || c0 >= 0x60 {
				return nil, fmt.Errorf("invalid katakana byte 0x%02x at offset %d", c0, i)
			}
			out = append(out, c0)
			i++
		default:
			if i+1 >= len(content) {
				return nil, fmt.Errorf("truncated JIS pair at offset %d", i)
			}
			c1 := content[i+1]
			if c0 < 0x21 || c0 > 0x7E || c1 < 0x21 || c1 > 0x7E {
				return nil, fmt.Errorf("invalid JIS pair 0x%02x 0x%02x at offset %d", c0, c1, i)
			}
			out = append(out, c0, c1)
			i += 2
		}
	}
	return out, nil
}

// selectBody 为同类 part 选择正文：优先保留非空白内容，但只有空白内容时
// 也必须保留，纯空白正文同样是正文。blank 是该值是否为空白的缓存，使保留
// 一个大正文后不必为每个后续 part 重新 TrimSpace 它。
func selectBody(dst *string, blank *bool, value string) {
	valueBlank := strings.TrimSpace(value) == ""
	if *dst == "" || (*blank && !valueBlank) {
		*dst = value
		*blank = valueBlank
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
