package handlers_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"mailcat/internal/models"
)

// 以下用例覆盖第四轮审查：结构化字段契约、multipart/related 根选择、
// UTF-16 BOM、ISO-2022-JP 字节对校验，以及未声明 charset 的兼容行为。

// TestStructuredBodyIsDecodedUnicode 锁定无 raw 请求的契约：body/html_body
// 是已解码的 Unicode 文本，headers 里的 CTE/charset 不适用于它们。
func TestStructuredBodyIsDecodedUnicode(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		html     string
		headers  map[string]string
		wantBody string
		wantHTML string
	}{
		{
			name:     "latin1_8bit",
			body:     "é",
			headers:  map[string]string{"content-type": "text/plain; charset=ISO-8859-1", "content-transfer-encoding": "8bit"},
			wantBody: "é",
		},
		{
			name:     "gbk_8bit",
			body:     "你好",
			headers:  map[string]string{"content-type": "text/plain; charset=GBK", "content-transfer-encoding": "8bit"},
			wantBody: "你好",
		},
		{
			name:     "base64_header_hello",
			body:     "hello",
			headers:  map[string]string{"content-type": "text/plain; charset=UTF-8", "content-transfer-encoding": "base64"},
			wantBody: "hello",
		},
		{
			name:     "base64_header_test",
			body:     "test",
			headers:  map[string]string{"content-type": "text/plain; charset=UTF-8", "content-transfer-encoding": "base64"},
			wantBody: "test",
		},
		{
			name:     "quoted_printable_literals",
			body:     "a=3D3Db a=3D b=20",
			headers:  map[string]string{"content-type": "text/plain; charset=UTF-8", "content-transfer-encoding": "quoted-printable"},
			wantBody: "a=3D3Db a=3D b=20",
		},
		{
			name:     "unknown_charset_ignored",
			body:     "hello",
			headers:  map[string]string{"content-type": "text/plain; charset=x-unknown"},
			wantBody: "hello",
		},
		{
			name:     "html_body_field",
			html:     "<p>你好</p>",
			headers:  map[string]string{"content-type": "text/html; charset=GBK", "content-transfer-encoding": "quoted-printable"},
			wantBody: "<p>你好</p>",
			wantHTML: "<p>你好</p>",
		},
		{
			name:     "html_body_only",
			body:     "<p>hello</p>",
			headers:  map[string]string{"content-type": "text/html; charset=UTF-8"},
			wantBody: "<p>hello</p>",
			wantHTML: "<p>hello</p>",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s, _ := newTestEnv(t)
			id := createEmail(t, s, models.EmailRequest{
				From:     "sender@example.com",
				To:       "receiver@example.com",
				Body:     test.body,
				HTMLBody: test.html,
				Headers:  test.headers,
			})

			detail := getDetail(t, s, id)
			if detail.Body != test.wantBody {
				t.Fatalf("detail body = %q, want %q", detail.Body, test.wantBody)
			}
			if test.wantHTML != "" && detail.HTMLBody != test.wantHTML {
				t.Errorf("detail html_body = %q, want %q", detail.HTMLBody, test.wantHTML)
			}
			if got := getList(t, s).Emails[0].Content; got != test.wantBody {
				t.Errorf("list content = %q, want %q", got, test.wantBody)
			}
		})
	}
}

// TestMultipartRelatedRootSelection 验证 multipart/related 按 start/Content-ID
// 选择根 part；没有 start 或找不到时取首 part；资源不作为正文替代。
func TestMultipartRelatedRootSelection(t *testing.T) {
	const resource = "<p>RESOURCE</p>"
	const main = "<p>MAIN</p>"

	related := func(start string) string {
		contentType := `Content-Type: multipart/related; boundary=b`
		if start != "" {
			contentType += `; start="` + start + `"`
		}
		return contentType + "\r\n\r\n" +
			"--b\r\nContent-Type: text/html; charset=utf-8\r\nContent-ID: <res>\r\n\r\n" + resource + "\r\n" +
			"--b\r\nContent-Type: text/html; charset=utf-8\r\nContent-ID: <main>\r\n\r\n" + main + "\r\n--b--\r\n"
	}

	tests := []struct {
		name     string
		raw      string
		wantBody string
		wantHTML string
	}{
		{
			name:     "start_selects_later_root",
			raw:      related("<main>"),
			wantBody: main,
			wantHTML: main,
		},
		{
			name:     "no_start_takes_first_part",
			raw:      related(""),
			wantBody: resource,
			wantHTML: resource,
		},
		{
			name:     "missing_start_falls_back_to_first_part",
			raw:      related("<absent>"),
			wantBody: resource,
			wantHTML: resource,
		},
		{
			name: "nested_related_inside_mixed",
			raw: "Content-Type: multipart/mixed; boundary=m\r\n\r\n" +
				"--m\r\nContent-Type: text/plain\r\n\r\nouter text\r\n" +
				"--m\r\nContent-Type: multipart/related; boundary=r; start=\"<main>\"\r\n\r\n" +
				"--r\r\nContent-Type: text/html\r\nContent-ID: <res>\r\n\r\n" + resource + "\r\n" +
				"--r\r\nContent-Type: text/html\r\nContent-ID: <main>\r\n\r\n" + main + "\r\n--r--\r\n" +
				"--m--\r\n",
			wantBody: "outer text",
			wantHTML: main,
		},
		{
			// start 指向附件时，根身份已确定但该根不可展示：正文为空，
			// 不回退到首 part 的资源正文。
			name: "declared_attachment_root_stays_empty",
			raw: "Content-Type: multipart/related; boundary=b; start=\"<main>\"\r\n\r\n" +
				"--b\r\nContent-Type: text/html\r\n\r\n" + resource + "\r\n" +
				"--b\r\nContent-Type: text/html\r\nContent-ID: <main>\r\nContent-Disposition: attachment\r\n\r\n" + main + "\r\n--b--\r\n",
			wantBody: "",
			wantHTML: "",
		},
		{
			// start 指向非文本 part 时同样保持空正文，不回退资源。
			name: "declared_nontext_root_stays_empty",
			raw: "Content-Type: multipart/related; boundary=b; start=\"<main>\"\r\n\r\n" +
				"--b\r\nContent-Type: text/html\r\n\r\n" + resource + "\r\n" +
				"--b\r\nContent-Type: application/pdf\r\nContent-ID: <main>\r\n\r\n%PDF-1.4\r\n--b--\r\n",
			wantBody: "",
			wantHTML: "",
		},
		{
			// 嵌套 related 中命中附件根时，内层根身份仍然生效，保持空正文。
			name: "nested_declared_attachment_root_stays_empty",
			raw: "Content-Type: multipart/mixed; boundary=m\r\n\r\n" +
				"--m\r\nContent-Type: multipart/related; boundary=r; start=\"<main>\"\r\n\r\n" +
				"--r\r\nContent-Type: text/html\r\n\r\n" + resource + "\r\n" +
				"--r\r\nContent-Type: text/html\r\nContent-ID: <main>\r\nContent-Disposition: attachment\r\n\r\n" + main + "\r\n--r--\r\n" +
				"--m--\r\n",
			wantBody: "",
			wantHTML: "",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s, _ := newTestEnv(t)
			id := createEmail(t, s, defaultRequest(test.raw))
			detail := getDetail(t, s, id)
			if detail.Body != test.wantBody || detail.HTMLBody != test.wantHTML {
				t.Fatalf("body=%q html=%q, want body=%q html=%q", detail.Body, detail.HTMLBody, test.wantBody, test.wantHTML)
			}
			if got := getList(t, s).Emails[0].Content; got != test.wantBody {
				t.Errorf("list content = %q, want %q", got, test.wantBody)
			}

			headers := loginAdmin(t, s)
			status, body := doRequest(t, http.MethodGet, s.URL+"/admin/api/emails", headers, nil)
			if status != http.StatusOK {
				t.Fatalf("GET /admin/api/emails status = %d, body = %s", status, body)
			}
			var admin adminEmailListResponse
			if err := json.Unmarshal(body, &admin); err != nil {
				t.Fatalf("decode admin list response: %v (body=%s)", err, body)
			}
			if len(admin.Emails) != 1 {
				t.Fatalf("admin list returned %d emails, want 1", len(admin.Emails))
			}
			if admin.Emails[0].Body != test.wantBody || admin.Emails[0].HTMLBody != test.wantHTML {
				t.Errorf("admin body=%q html=%q, want body=%q html=%q", admin.Emails[0].Body, admin.Emails[0].HTMLBody, test.wantBody, test.wantHTML)
			}
		})
	}
}

// TestUTF16BOMDecoding 验证 MIME charset=UTF-16 按 RFC 2781 使用并消费 BOM，
// 无 BOM 时默认大端；显式 UTF-16LE/BE 保持固定字节序。
func TestUTF16BOMDecoding(t *testing.T) {
	valid := []struct {
		name        string
		contentType string
		body        []byte
		want        string
	}{
		{"utf16_be_bom", "text/plain; charset=UTF-16", []byte{0xFE, 0xFF, 0x00, 0x41}, "A"},
		{"utf16_le_bom", "text/plain; charset=UTF-16", []byte{0xFF, 0xFE, 0x41, 0x00}, "A"},
		{"utf16_no_bom_defaults_be", "text/plain; charset=UTF-16", []byte{0x00, 0x41}, "A"},
		{"utf16_no_bom_le_bytes", "text/plain; charset=UTF-16", []byte{0x41, 0x00}, "䄀"},
		{"utf16_be_bom_replacement", "text/plain; charset=UTF-16", []byte{0xFE, 0xFF, 0xFF, 0xFD}, "�"},
		{"utf16_le_bom_replacement", "text/plain; charset=UTF-16", []byte{0xFF, 0xFE, 0xFD, 0xFF}, "�"},
		{"utf16be_bom_is_content", "text/plain; charset=UTF-16BE", []byte{0xFE, 0xFF, 0x00, 0x41}, "\ufeffA"},
		{"utf16le_bom_is_content", "text/plain; charset=UTF-16LE", []byte{0xFF, 0xFE, 0x41, 0x00}, "\ufeffA"},
	}
	for _, test := range valid {
		t.Run("accept_"+test.name, func(t *testing.T) {
			s, _ := newTestEnv(t)
			id := createEmail(t, s, rawBase64Request(test.contentType, test.body))
			if got := getDetail(t, s, id).Body; got != test.want {
				t.Fatalf("body = %q, want %q", got, test.want)
			}
		})
	}

	invalid := []struct {
		name        string
		contentType string
		body        []byte
	}{
		{"utf16_lone_surrogate", "text/plain; charset=UTF-16", []byte{0xFE, 0xFF, 0xD8, 0x00}},
		{"utf16_truncated_unit", "text/plain; charset=UTF-16", []byte{0xFE, 0xFF, 0x00}},
		{"utf16le_lone_surrogate", "text/plain; charset=UTF-16LE", []byte{0x00, 0xD8}},
	}
	for _, test := range invalid {
		t.Run("reject_"+test.name, func(t *testing.T) {
			s, db := newTestEnv(t)
			status, body := doRequest(t, http.MethodPost, s.URL+"/api/v1/emails", apiHeaders(), rawBase64Request(test.contentType, test.body))
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d: %s", status, http.StatusBadRequest, body)
			}
			list, err := db.GetEmails(1, 10)
			if err != nil {
				t.Fatal(err)
			}
			if list.Total != 0 {
				t.Errorf("rejected email was stored: total = %d", list.Total)
			}
		})
	}
}

// TestISO2022JPBytePairValidation 验证 ISO-2022-JP 的 JIS 区点按 RFC 1468
// 校验，不依赖 x/text 的替换字符行为。
func TestISO2022JPBytePairValidation(t *testing.T) {
	valid := []struct {
		name string
		body []byte
		want string
	}{
		{"jis0208_escape_b", []byte{0x1B, 0x24, 0x42, 0x31, 0x21, 0x1B, 0x28, 0x42}, "院"},
		{"jis0208_escape_at", []byte{0x1B, 0x24, 0x40, 0x31, 0x21, 0x1B, 0x28, 0x42}, "院"},
		{"jis0212_escape", []byte{0x1B, 0x24, 0x28, 0x44, 0x22, 0x2F, 0x1B, 0x28, 0x42}, "˘"},
		{"roman_state", []byte{0x1B, 0x28, 0x4A, 0x41, 0x1B, 0x28, 0x42, 0x42}, "AB"},
		{"newline_returns_to_ascii", []byte{0x1B, 0x24, 0x42, 0x31, 0x21, 0x0A, 0x41}, "院\nA"},
	}
	for _, test := range valid {
		t.Run("accept_"+test.name, func(t *testing.T) {
			s, _ := newTestEnv(t)
			id := createEmail(t, s, rawBase64Request("text/plain; charset=ISO-2022-JP", test.body))
			if got := getDetail(t, s, id).Body; test.want != "" && got != test.want {
				t.Fatalf("body = %q, want %q", got, test.want)
			}
		})
	}

	invalid := []struct {
		name string
		body []byte
	}{
		{"out_of_range_second_byte", []byte{0x1B, 0x24, 0x42, 0x30, 0x7F, 0x1B, 0x28, 0x42}},
		{"out_of_range_first_byte", []byte{0x1B, 0x24, 0x42, 0x20, 0x21, 0x1B, 0x28, 0x42}},
		{"truncated_pair", []byte{0x1B, 0x24, 0x42, 0x31}},
		{"unknown_escape", []byte{0x1B, 0x28, 0x58, 0x41}},
		{"eight_bit_byte", []byte{0x1B, 0x24, 0x42, 0x31, 0x21, 0x1B, 0x28, 0x42, 0x80}},
		{"csiso2022jp_alias", []byte{0x1B, 0x24, 0x42, 0x30, 0x7F, 0x1B, 0x28, 0x42}},
	}
	for _, test := range invalid {
		t.Run("reject_"+test.name, func(t *testing.T) {
			s, db := newTestEnv(t)
			charset := "ISO-2022-JP"
			if test.name == "csiso2022jp_alias" {
				charset = "csiso2022jp"
			}
			status, body := doRequest(t, http.MethodPost, s.URL+"/api/v1/emails", apiHeaders(), rawBase64Request("text/plain; charset="+charset, test.body))
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d: %s", status, http.StatusBadRequest, body)
			}
			list, err := db.GetEmails(1, 10)
			if err != nil {
				t.Fatal(err)
			}
			if list.Total != 0 {
				t.Errorf("rejected email was stored: total = %d", list.Total)
			}
		})
	}
}

// TestUndeclaredCharsetKeepsBytes 锁定未声明 charset 的兼容行为：字节原样
// 保存，不做猜测；JSON 响应可能显示 U+FFFD，但数据库内容不变。
func TestUndeclaredCharsetKeepsBytes(t *testing.T) {
	s, db := newTestEnv(t)
	// JSON 字符串无法承载非法 UTF-8 字节，用 base64 传输原始报文。
	id := createEmail(t, s, rawBase64Request("text/plain", []byte{0xFF}))

	stored, err := db.GetEmailByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Body != "\xff" {
		t.Errorf("stored body = %q, want raw byte 0xFF", stored.Body)
	}
	if got := getDetail(t, s, id).Body; got != "�" {
		t.Errorf("JSON body = %q, want U+FFFD display", got)
	}
}
