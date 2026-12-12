package handlers

import (
	"fmt"
	"strings"
	"testing"
)

// BenchmarkTextToHTMLTrailingPunctuation 验证尾部标点处理随输入线性增长。
func BenchmarkTextToHTMLTrailingPunctuation(b *testing.B) {
	for _, n := range []int{1024, 8192, 65536, 524288} {
		text := "https://example.com/x" + strings.Repeat(")", n)
		b.Run(fmt.Sprintf("parens_%d", n), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				textToHTML(text)
			}
		})
	}
}

// BenchmarkMultipartWhitespaceCandidates 验证空白候选选择不会随 part 数量
// 反复扫描已保留的大正文。
func BenchmarkMultipartWhitespaceCandidates(b *testing.B) {
	for _, parts := range []int{100, 1000, 10000} {
		raw := "Content-Type: multipart/alternative; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\n" +
			strings.Repeat(" ", 1<<20) + "\r\n"
		raw += strings.Repeat("--b\r\nContent-Type: text/plain\r\n\r\n \r\n", parts)
		raw += "--b--\r\n"
		b.Run(fmt.Sprintf("parts_%d", parts), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if _, err := parseRawEmail(raw); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
