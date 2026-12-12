package handlers_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"mailcat/internal/models"
)

// 以下用例来自第三轮独立审查以及随之补充的边界，覆盖接收边界的容器、
// 非 raw charset、根附件与非法字符集字节。函数名刻意不与审查 overlay
// 中的 TestReview* 重名，便于 overlay 与正式回归同时编译执行。

// rawBase64Request 用 base64 传输任意原始字节：JSON 字符串无法承载非法 UTF-8。
func rawBase64Request(contentType string, body []byte) models.EmailRequest {
	raw := append([]byte("Content-Type: "+contentType+"\r\nContent-Transfer-Encoding: 8bit\r\n\r\n"), body...)
	return models.EmailRequest{
		From:             "sender@example.com",
		To:               "receiver@example.com",
		RawEmailBase64:   base64.StdEncoding.EncodeToString(raw),
		RawEmailEncoding: "base64",
	}
}

func adminEmails(t *testing.T, serverURL string, headers map[string]string) []models.Email {
	t.Helper()

	status, body := doRequest(t, http.MethodGet, serverURL+"/admin/api/emails", headers, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /admin/api/emails status = %d, body = %s", status, body)
	}
	var response adminEmailListResponse
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decode admin list: %v (body=%s)", err, body)
	}
	return response.Emails
}

// TestRegression3MultipartContainerPreservesBody 验证非 raw 的 multipart 容器
// 不会清空客户端提交的 body/html_body，外层 CTE/charset 也不应用到这些字段。
func TestRegression3MultipartContainerPreservesBody(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		html     string
		wantBody string
		wantHTML string
	}{
		{
			name:     "body_and_html",
			body:     "你好",
			html:     "<p>你好</p>",
			wantBody: "你好",
			wantHTML: "<p>你好</p>",
		},
		{
			name:     "body_only",
			body:     "hello",
			wantBody: "hello",
		},
		{
			name:     "html_only",
			html:     "<p>hello</p>",
			wantBody: "<p>hello</p>",
			wantHTML: "<p>hello</p>",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s, _ := newTestEnv(t)
			req := models.EmailRequest{
				From:     "sender@example.com",
				To:       "receiver@example.com",
				Body:     test.body,
				HTMLBody: test.html,
				Headers: map[string]string{
					// 外层 CTE/charset 只描述容器，不能作用于结构化字段。
					"content-type":              "multipart/alternative; boundary=x; charset=GBK",
					"content-transfer-encoding": "base64",
				},
			}

			id := createEmail(t, s, req)
			detail := getDetail(t, s, id)
			if detail.Body != test.wantBody || detail.HTMLBody != test.wantHTML {
				t.Fatalf("multipart container altered structured body: body=%q html=%q, want body=%q html=%q",
					detail.Body, detail.HTMLBody, test.wantBody, test.wantHTML)
			}
			if again := getDetail(t, s, id); again != detail {
				t.Errorf("repeated detail read changed: first=%+v second=%+v", detail, again)
			}

			list := getList(t, s)
			if len(list.Emails) != 1 || list.Emails[0].Content != test.wantBody {
				t.Errorf("list content = %q, want %q", list.Emails[0].Content, test.wantBody)
			}

			admin := adminEmails(t, s.URL, loginAdmin(t, s))
			if len(admin) != 1 {
				t.Fatalf("admin list has %d rows, want 1", len(admin))
			}
			if admin[0].Body != test.wantBody || admin[0].HTMLBody != test.wantHTML {
				t.Errorf("admin body=%q html=%q, want body=%q html=%q",
					admin[0].Body, admin[0].HTMLBody, test.wantBody, test.wantHTML)
			}
		})
	}
}

// TestRegression3NonRawCharset 验证非 raw 单 part 在 CTE 解码后按声明 charset
// 转为 UTF-8，未知 charset 返回 400，UTF-8/ASCII 保持不变。
func TestRegression3NonRawCharset(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		cte         string
		body        string
		wantBody    string
		wantHTML    string
	}{
		{
			name:        "plain_gbk_quoted_printable",
			contentType: "text/plain; charset=GBK",
			cte:         "quoted-printable",
			body:        "=C4=E3=BA=C3",
			wantBody:    "你好",
		},
		{
			name:        "html_gbk_quoted_printable",
			contentType: "text/html; charset=GBK",
			cte:         "quoted-printable",
			body:        "<p>=C4=E3=BA=C3</p>",
			wantBody:    "<p>你好</p>",
			wantHTML:    "<p>你好</p>",
		},
		{
			name:        "utf8_unchanged",
			contentType: "text/plain; charset=UTF-8",
			body:        "你好",
			wantBody:    "你好",
		},
		{
			name:        "ascii_unchanged",
			contentType: "text/plain; charset=us-ascii",
			cte:         "7bit",
			body:        "plain ascii",
			wantBody:    "plain ascii",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s, _ := newTestEnv(t)
			req := models.EmailRequest{
				From:    "sender@example.com",
				To:      "receiver@example.com",
				Body:    test.body,
				Headers: map[string]string{"content-type": test.contentType},
			}
			if test.cte != "" {
				req.Headers["content-transfer-encoding"] = test.cte
			}

			id := createEmail(t, s, req)
			detail := getDetail(t, s, id)
			if detail.Body != test.wantBody {
				t.Fatalf("detail body = %q, want %q", detail.Body, test.wantBody)
			}
			if test.wantHTML != "" && detail.HTMLBody != test.wantHTML {
				t.Errorf("detail html_body = %q, want %q", detail.HTMLBody, test.wantHTML)
			}
			if strings.ContainsRune(detail.Body, '�') {
				t.Errorf("detail body contains U+FFFD: %q", detail.Body)
			}
			if got := getList(t, s).Emails[0].Content; got != test.wantBody {
				t.Errorf("list content = %q, want %q", got, test.wantBody)
			}
		})
	}

	t.Run("unknown_charset_rejected", func(t *testing.T) {
		s, db := newTestEnv(t)
		req := models.EmailRequest{
			From: "sender@example.com",
			To:   "receiver@example.com",
			Body: "hello",
			Headers: map[string]string{
				"content-type": "text/plain; charset=x-unknown",
			},
		}
		status, body := doRequest(t, http.MethodPost, s.URL+"/api/v1/emails", apiHeaders(), req)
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

// TestRegression3RootMultipartAttachment 验证顶层 multipart 自带
// Content-Disposition: attachment 时整棵树都按附件处理，不产生正文。
func TestRegression3RootMultipartAttachment(t *testing.T) {
	const rootAttachment = "Content-Type: multipart/mixed; boundary=x\r\n" +
		"Content-Disposition: attachment; filename=message.mime\r\n\r\n" +
		"--x\r\nContent-Type: text/plain\r\n\r\nattachment text\r\n--x--\r\n"
	const normalMultipart = "Content-Type: multipart/alternative; boundary=x\r\n\r\n" +
		"--x\r\nContent-Type: text/plain\r\n\r\nnormal text\r\n" +
		"--x\r\nContent-Type: text/html\r\n\r\n<p>normal html</p>\r\n--x--\r\n"

	t.Run("root_attachment", func(t *testing.T) {
		s, db := newTestEnv(t)
		id := createEmail(t, s, defaultRequest(rootAttachment))
		detail := getDetail(t, s, id)
		if detail.Body != "" || detail.HTMLBody != "" {
			t.Fatalf("root attachment leaked into body: body=%q html=%q", detail.Body, detail.HTMLBody)
		}
		if got := getList(t, s).Emails[0].Content; got != "" {
			t.Errorf("list content = %q, want empty", got)
		}
		admin := adminEmails(t, s.URL, loginAdmin(t, s))
		if len(admin) != 1 || admin[0].Body != "" || admin[0].HTMLBody != "" {
			t.Errorf("admin body=%q html=%q, want empty", admin[0].Body, admin[0].HTMLBody)
		}

		// 附件内容仍以原始报文保存，读取路径不得擅自补正文。
		stored, err := db.GetEmailByID(id)
		if err != nil {
			t.Fatal(err)
		}
		if stored.RawEmail != rootAttachment {
			t.Errorf("stored raw email was altered: got %q, want %q", stored.RawEmail, rootAttachment)
		}
	})

	t.Run("normal_multipart_still_parsed", func(t *testing.T) {
		s, _ := newTestEnv(t)
		id := createEmail(t, s, defaultRequest(normalMultipart))
		detail := getDetail(t, s, id)
		if detail.Body != "normal text" {
			t.Errorf("detail body = %q, want %q", detail.Body, "normal text")
		}
		if detail.HTMLBody != "<p>normal html</p>" {
			t.Errorf("detail html_body = %q, want %q", detail.HTMLBody, "<p>normal html</p>")
		}
	})
}

// TestRegression3InvalidCharsetBytes 验证非法字符集字节在接收边界返回 400 且
// 不入库；合法内容（含合法非双射映射）仍被接受。
func TestRegression3InvalidCharsetBytes(t *testing.T) {
	invalid := []struct {
		name        string
		contentType string
		body        []byte
	}{
		{"gbk_single_0x81", "text/plain; charset=GBK", []byte{0x81}},
		{"utf8_single_0xff", "text/plain; charset=UTF-8", []byte{0xff}},
		{"gbk_truncated_multibyte", "text/plain; charset=GBK", []byte{0xC4}},
		{"utf8_truncated_multibyte", "text/plain; charset=UTF-8", []byte{0xE4, 0xBD}},
		{"gb18030_invalid_second_byte", "text/plain; charset=GB18030", []byte{0x81, 0x7F}},
		{"ascii_high_byte", "text/plain; charset=us-ascii", []byte{0x80}},
		// 合法 U+FFFD 序列不能成为其他非法字节的挡箭牌。
		{"gb18030_invalid_before_replacement", "text/plain; charset=GB18030", []byte{0xFF, 0x84, 0x31, 0xA4, 0x37}},
		{"gb18030_invalid_after_replacement", "text/plain; charset=GB18030", []byte{0x84, 0x31, 0xA4, 0x37, 0xFF}},
		{"gb18030_truncated_after_euro", "text/plain; charset=GB18030", []byte{0x80, 0x84, 0x31, 0xA4}},
		{"utf16le_lone_surrogate_after_replacement", "text/plain; charset=UTF-16LE", []byte{0xFD, 0xFF, 0x00, 0xD8}},
		{"utf16le_lone_surrogate_before_replacement", "text/plain; charset=UTF-16LE", []byte{0x00, 0xD8, 0xFD, 0xFF}},
		// WHATWG 把未实现的字符集映射为 replacement，不能当作正文接受。
		{"replacement_charset", "text/plain; charset=iso-2022-cn", []byte("hello")},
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
			if got := getList(t, s); got.Total != 0 || len(got.Emails) != 0 {
				t.Errorf("list returned %d rows after rejection", got.Total)
			}
			if admin := adminEmails(t, s.URL, loginAdmin(t, s)); len(admin) != 0 {
				t.Errorf("admin list returned %d rows after rejection", len(admin))
			}
		})
	}

	valid := []struct {
		name        string
		contentType string
		body        []byte
		want        string
	}{
		{"utf8_literal_replacement_char", "text/plain; charset=UTF-8", []byte("�"), "�"},
		{"utf8_chinese", "text/plain; charset=UTF-8", []byte("你好"), "你好"},
		{"gbk_chinese", "text/plain; charset=GBK", gbkNiHao, "你好"},
		{"gb2312_chinese", "text/plain; charset=GB2312", gbkNiHao, "你好"},
		{"gb18030_chinese", "text/plain; charset=GB18030", gbkNiHao, "你好"},
		// GBK 中 0xA2E3 与 0xA3A0 是非规范表示：解码为 € 与 U+3000，
		// 重新编码会得到 0x80 与 0xA1A1，不得因此误拒。
		{"gbk_noncanonical_euro", "text/plain; charset=GBK", []byte{0xA2, 0xE3}, "€"},
		{"gbk_noncanonical_ideographic_space", "text/plain; charset=GBK", []byte{0xA3, 0xA0}, "　"},
		// GB18030 把 0x80 解码为 €，规范编码为 0xA2E3，同样不得误拒。
		{"gb18030_euro_0x80", "text/plain; charset=GB18030", []byte{0x80}, "€"},
		// 合法 GB18030 可以编码 U+FFFD；能逐字节往返，必须通过。
		{"gb18030_encoded_replacement_char", "text/plain; charset=GB18030", []byte{0x84, 0x31, 0xA4, 0x37}, "�"},
		// 0x80（规范形式为 0xA2E3）与 U+FFFD 的规范序列是各自有效的序列，
		// 组合后不能因为存在非规范映射就整体拒绝。
		{"gb18030_euro_then_replacement_char", "text/plain; charset=GB18030", []byte{0x80, 0x84, 0x31, 0xA4, 0x37}, "€�"},
		{"gb18030_replacement_char_then_euro", "text/plain; charset=GB18030", []byte{0x84, 0x31, 0xA4, 0x37, 0x80}, "�€"},
		{"gb18030_repeated_replacement_chars", "text/plain; charset=GB18030", []byte{0x84, 0x31, 0xA4, 0x37, 0x84, 0x31, 0xA4, 0x37}, "��"},
		{"gb18030_chinese_euro_replacement", "text/plain; charset=GB18030", []byte{0xC4, 0xE3, 0xBA, 0xC3, 0x80, 0x84, 0x31, 0xA4, 0x37}, "你好€�"},
		// UTF-16LE 的 U+FFFD 规范编码是 0xFD 0xFF，同样必须与非法代理项区分。
		{"utf16le_replacement_and_ascii", "text/plain; charset=UTF-16LE", []byte{0xFD, 0xFF, 0x41, 0x00}, "�A"},
		{"utf16le_ascii_and_replacement", "text/plain; charset=UTF-16LE", []byte{0x41, 0x00, 0xFD, 0xFF}, "A�"},
	}

	for _, test := range valid {
		t.Run("accept_"+test.name, func(t *testing.T) {
			s, _ := newTestEnv(t)
			id := createEmail(t, s, rawBase64Request(test.contentType, test.body))

			detail := getDetail(t, s, id)
			if detail.Body != test.want {
				t.Fatalf("detail body = %q, want %q", detail.Body, test.want)
			}
			if strings.ContainsRune(detail.Body, '�') && !strings.ContainsRune(test.want, '�') {
				t.Errorf("detail body was replaced with U+FFFD: %q", detail.Body)
			}
			if again := getDetail(t, s, id); again != detail {
				t.Errorf("repeated detail read changed: first=%+v second=%+v", detail, again)
			}
			if got := getList(t, s).Emails[0].Content; got != test.want {
				t.Errorf("list content = %q, want %q", got, test.want)
			}
			admin := adminEmails(t, s.URL, loginAdmin(t, s))
			if len(admin) != 1 || admin[0].Body != test.want {
				t.Errorf("admin body = %q, want %q", admin[0].Body, test.want)
			}
		})
	}
}
