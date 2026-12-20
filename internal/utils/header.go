package utils

import (
	"mime"

	"golang.org/x/net/html/charset"
)

// wordDecoder 解码 RFC 2047 编码字（B/Q），并按 charset 标签转换字符集。
// GB2312/GBK 等非 UTF-8 主题依赖 CharsetReader 才能正确解码。
var wordDecoder = &mime.WordDecoder{CharsetReader: charset.NewReaderLabel}

// DecodeHeader 解码邮件头部中的 RFC 2047 编码字。
// 对普通文本是幂等的，无法解码时返回原文。
func DecodeHeader(value string) string {
	decoded, err := wordDecoder.DecodeHeader(value)
	if err != nil {
		return value
	}
	return decoded
}
