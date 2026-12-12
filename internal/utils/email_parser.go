package utils

import (
	"encoding/base64"
	"fmt"
	"io"
	"mime/quotedprintable"
	"strings"
)

// DecodeTransferEncoding 按 MIME 的 Content-Transfer-Encoding 解码内容。
// 未知编码返回错误，调用方必须把失败上抛，不能静默保留原文。
func DecodeTransferEncoding(content, encoding string) (string, error) {
	return decodeByEncoding(content, encoding)
}

// decodeByEncoding 根据指定编码解码内容
func decodeByEncoding(content, encoding string) (string, error) {
	encoding = strings.ToLower(strings.TrimSpace(encoding))

	switch encoding {
	case "base64":
		// Go 的 base64.StdEncoding 会忽略 CR/LF，但不忽略空格和 TAB；这里额外
		// 剔除空白，用于处理 MIME 折行/折叠产生的空白。
		cleanContent := strings.Map(func(r rune) rune {
			if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
				return -1
			}
			return r
		}, content)
		decoded, err := base64.StdEncoding.DecodeString(cleanContent)
		if err != nil {
			return content, err
		}
		return string(decoded), nil

	case "quoted-printable":
		reader := quotedprintable.NewReader(strings.NewReader(content))
		decoded, err := io.ReadAll(reader)
		if err != nil {
			return content, err
		}
		return string(decoded), nil

	case "7bit", "8bit", "binary", "":
		return content, nil

	default:
		return content, fmt.Errorf("unknown content-transfer-encoding %q", encoding)
	}
}
