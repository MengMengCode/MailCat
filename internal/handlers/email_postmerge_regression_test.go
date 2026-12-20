package handlers_test

import (
	"encoding/json"
	"strings"
	"testing"

	"mailcat/internal/models"
)

// TestISO2022JPLineEndings 验证 ISO-2022-JP 的 CRLF/LF/CR 行尾不再被当成
// JIS 双字节的越界首字节：JIS 状态下行尾先回到 ASCII，下一条 ESC 再切回 JIS。
func TestISO2022JPLineEndings(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{
			name: "crlf_after_jis_switch_back",
			body: "\x1b$B\x31\x21\x31\x22\x1b(B\r\n\x1b$B\x31\x23\x31\x24\x1b(B\r\n",
			want: "院陰\r\n隠韻\r\n",
		},
		{
			name: "lf_after_jis",
			body: "\x1b$B\x31\x21\x31\x22\x1b(B\n\x1b$B\x31\x23\x31\x24\x1b(B\n",
			want: "院陰\n隠韻\n",
		},
		{
			name: "crlf_inside_jis_line_before_ascii",
			body: "\x1b$B\x31\x21\x1b(B\r\nplain\r\n",
			want: "院\r\nplain\r\n",
		},
		{
			name: "bare_cr_inside_jis_resets",
			body: "\x1b$B\x31\x21\r\x1b$B\x31\x22\x1b(B",
			want: "院\r陰",
		},
		{
			name: "ascii_line_after_crlf_in_jis",
			body: "\x1b$B\x31\x21\x1b(B\r\nnext\r\n",
			want: "院\r\nnext\r\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s, _ := newTestEnv(t)
			body := []byte(test.body)
			id := createEmail(t, s, rawBase64Request("text/plain; charset=ISO-2022-JP", body))
			if got := getDetail(t, s, id).Body; got != test.want {
				t.Fatalf("body = %q, want %q", got, test.want)
			}
		})
	}
}

// TestISO2022JPNonCompliantCRLFStaysASCIINextLine 验证发送方未在行尾切回 ASCII
// 时，行尾被视为回到 ASCII，后续 ASCII 行不再被误判为 JIS 双字节（不返回 400）。
func TestISO2022JPNonCompliantCRLFStaysASCIINextLine(t *testing.T) {
	s, _ := newTestEnv(t)
	body := []byte("\x1b$B\x31\x21\x31\x22\r\nnext line\r\n")
	id := createEmail(t, s, rawBase64Request("text/plain; charset=ISO-2022-JP", body))
	if got := getDetail(t, s, id).Body; got != "院陰\r\nnext line\r\n" {
		t.Fatalf("body = %q, want 院陰 + CRLF + next line", got)
	}
}

// TestNestedMultipartDepthLimited 验证嵌套 multipart 在到达深度上限前正常解析、
// 超过上限的恶意报文返回 400 且不会进入解析器。
func TestNestedMultipartDepthLimited(t *testing.T) {
	const maxDepth = 32

	buildNested := func(depth int) string {
		var b strings.Builder
		for i := 0; i < depth; i++ {
			b.WriteString("--b")
			b.WriteString(intToString(i))
			b.WriteString("\r\n")
			if i == depth-1 {
				b.WriteString("Content-Type: text/plain; charset=utf-8\r\n\r\nhello\r\n")
			} else {
				b.WriteString("Content-Type: multipart/mixed; boundary=b")
				b.WriteString(intToString(i + 1))
				b.WriteString("\r\n\r\n")
			}
		}
		for i := depth - 1; i >= 0; i-- {
			b.WriteString("--b")
			b.WriteString(intToString(i))
			b.WriteString("--\r\n")
		}
		return "Content-Type: multipart/mixed; boundary=b0\r\n\r\n" + b.String()
	}

	t.Run("at_limit_parses", func(t *testing.T) {
		s, _ := newTestEnv(t)
		id := createEmail(t, s, defaultRequest(buildNested(maxDepth)))
		if got := getDetail(t, s, id).Body; got != "hello" {
			t.Fatalf("body = %q, want hello", got)
		}
	})

	t.Run("over_limit_rejected_and_not_stored", func(t *testing.T) {
		s, db := newTestEnv(t)
		status, body := doRequest(t, "POST", s.URL+"/api/v1/emails", apiHeaders(), defaultRequest(buildNested(maxDepth+1)))
		if status != 400 {
			t.Fatalf("status = %d, want 400, body = %s", status, body)
		}
		list, err := db.GetEmails(1, 10)
		if err != nil {
			t.Fatal(err)
		}
		if list.Total != 0 {
			t.Fatalf("rejected multipart was stored: total = %d", list.Total)
		}
	})

	t.Run("part_count_limit", func(t *testing.T) {
		s, db := newTestEnv(t)
		var b strings.Builder
		b.WriteString("Content-Type: multipart/mixed; boundary=b\r\n\r\n")
		for i := 0; i < 1200; i++ {
			b.WriteString("--b\r\nContent-Type: text/plain\r\n\r\nx\r\n")
		}
		b.WriteString("--b--\r\n")
		status, body := doRequest(t, "POST", s.URL+"/api/v1/emails", apiHeaders(), defaultRequest(b.String()))
		if status != 400 {
			t.Fatalf("status = %d, want 400, body = %s", status, body)
		}
		list, err := db.GetEmails(1, 10)
		if err != nil {
			t.Fatal(err)
		}
		if list.Total != 0 {
			t.Fatalf("over-limit part list was stored: total = %d", list.Total)
		}
	})
}

func intToString(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [8]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// TestCreateResponseOmitsRawEmail 验证接收响应不再回显原始报文（即使数据库里
// 仍保存完整 raw），且字段其余内容（id/subject/body）照常返回。
func TestCreateResponseOmitsRawEmail(t *testing.T) {
	s, db := newTestEnv(t)
	raw := "Subject: reply\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nhello\r\n"

	status, body := doRequest(t, "POST", s.URL+"/api/v1/emails", apiHeaders(), defaultRequest(raw))
	if status != 201 {
		t.Fatalf("status = %d, body = %s", status, body)
	}
	var created struct {
		Email models.Email `json:"email"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("decode create response: %v (body=%s)", err, body)
	}
	if created.Email.RawEmail != "" {
		t.Errorf("create response echoed raw_email (%d bytes)", len(created.Email.RawEmail))
	}
	if created.Email.ID == 0 || created.Email.Subject != "reply" {
		t.Errorf("create response missing fields: %+v", created.Email)
	}
	stored, err := db.GetEmailByID(created.Email.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.RawEmail != raw {
		t.Errorf("stored raw_email was altered: got %q, want %q", stored.RawEmail, raw)
	}
}

// TestCharsetSystemAliases 验证常见系统字符集标签别名（cp936/cp950）按
// 对应编码解码，而不被当成未知 charset 拒绝；utf16 别名按 BOM 判序。
func TestCharsetSystemAliases(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		body        []byte
		want        string
	}{
		{"cp936", "text/plain; charset=cp936", gbkNiHao, "你好"},
		{"cp950", "text/plain; charset=cp950", []byte{0xA7, 0x41}, "你"},
		{"utf16_alias", "text/plain; charset=utf16", []byte{0xFE, 0xFF, 0x00, 0x41}, "A"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s, _ := newTestEnv(t)
			id := createEmail(t, s, rawBase64Request(test.contentType, test.body))
			if got := getDetail(t, s, id).Body; got != test.want {
				t.Fatalf("body = %q, want %q", got, test.want)
			}
		})
	}
}
