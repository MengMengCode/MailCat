package handlers_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"mailcat/internal/models"
)

// 以下用例来自独立审查，覆盖接收/读取边界最容易回归的五个行为。

// TestReviewHTMLOnlyContent 验证 HTML-only 邮件在列表与详情中仍有非空正文。
func TestReviewHTMLOnlyContent(t *testing.T) {
	s, _ := newTestEnv(t)
	id := createEmail(t, s, defaultRequest("Content-Type: text/html\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n<p>=E4=BD=A0=E5=A5=BD</p>"))
	d := getDetail(t, s, id)
	l := getList(t, s)
	if d.Body == "" || l.Emails[0].Content == "" {
		t.Fatalf("HTML-only loses API body/content: body=%q content=%q html=%q", d.Body, l.Emails[0].Content, d.HTMLBody)
	}
	if d.HTMLBody != "<p>你好</p>" {
		t.Fatalf("HTML-only html_body = %q, want %q", d.HTMLBody, "<p>你好</p>")
	}
}

// TestReviewRawWhitespace 验证 raw 正文的首尾空白（包括全空白正文）逐字节保留。
func TestReviewRawWhitespace(t *testing.T) {
	s, _ := newTestEnv(t)
	want := "  hello\r\n\r\n  "
	id := createEmail(t, s, defaultRequest("Content-Type: text/plain\r\n\r\n"+want))
	if got := getDetail(t, s, id).Body; got != want {
		t.Fatalf("raw body altered: got=%q want=%q", got, want)
	}
}

// TestReviewHistoricalRaw 验证绕过接收解码写入的历史行，在读取时仍能解析 raw。
func TestReviewHistoricalRaw(t *testing.T) {
	s, db := newTestEnv(t)
	req := defaultRequest("Content-Type: text/plain\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n=E4=BD=A0=E5=A5=BD")
	row, err := db.SaveEmail(&req)
	if err != nil {
		t.Fatal(err)
	}
	if got := getDetail(t, s, row.ID).Body; got != "你好" {
		t.Fatalf("historical raw is no longer parsed: %q", got)
	}
	if got := getList(t, s).Emails[0].Content; got != "你好" {
		t.Fatalf("historical raw list content = %q, want %q", got, "你好")
	}

	status, body := doRequest(t, http.MethodGet, s.URL+"/admin/api/emails", loginAdmin(t, s), nil)
	if status != http.StatusOK {
		t.Fatalf("GET /admin/api/emails status = %d, body = %s", status, body)
	}
	var adminList adminEmailListResponse
	if err := json.Unmarshal(body, &adminList); err != nil {
		t.Fatalf("decode admin list: %v (body=%s)", err, body)
	}
	if len(adminList.Emails) != 1 || adminList.Emails[0].Body != "你好" {
		t.Fatalf("historical raw admin list = %+v, want body %q", adminList.Emails, "你好")
	}
}

// TestReviewMalformedMultipart 验证畸形 multipart 不得以 201 静默接收。
func TestReviewMalformedMultipart(t *testing.T) {
	s, db := newTestEnv(t)
	req := defaultRequest("Content-Type: multipart/alternative; boundary=x\r\n\r\n--x\r\nContent-Type: text/plain\r\n\r\nhello")
	status, b := doRequest(t, http.MethodPost, s.URL+"/api/v1/emails", apiHeaders(), req)
	if status == http.StatusCreated {
		t.Fatalf("malformed multipart accepted as success: %s", b)
	}
	if status != http.StatusBadRequest {
		t.Fatalf("malformed multipart status = %d, want %d: %s", status, http.StatusBadRequest, b)
	}
	list, err := db.GetEmails(1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if list.Total != 0 {
		t.Fatalf("malformed multipart stored %d records, want 0", list.Total)
	}
}

// TestReviewSubjectDecodedOnce 验证主题只在接收边界解码一次：内层编码字必须原样保留。
func TestReviewSubjectDecodedOnce(t *testing.T) {
	s, _ := newTestEnv(t)
	want := "=?UTF-8?Q?hello?="
	raw := "Subject: =?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(want)) + "?=\r\nContent-Type: text/plain\r\n\r\nbody"

	status, body := doRequest(t, http.MethodPost, s.URL+"/api/v1/emails", apiHeaders(), defaultRequest(raw))
	if status != http.StatusCreated {
		t.Fatalf("POST /api/v1/emails status = %d, body = %s", status, body)
	}
	var created struct {
		Email models.Email `json:"email"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("decode create response: %v (body=%s)", err, body)
	}
	if created.Email.Subject != want {
		t.Errorf("create response subject decoded twice: got=%q want=%q", created.Email.Subject, want)
	}

	if got := getDetail(t, s, created.Email.ID).Subject; got != want {
		t.Fatalf("subject decoded twice: got=%q want=%q", got, want)
	}
	if got := getList(t, s).Emails[0].Subject; got != want {
		t.Errorf("list subject decoded twice: got=%q want=%q", got, want)
	}
}

// TestReviewHistoricalPartialRawBackfill 验证绕过接收解码写入的历史行只缺一栏正文时，
// 读取路径只补齐缺失栏位：另一栏已存储的内容不得被覆盖或当作 raw 的替代品。
func TestReviewHistoricalPartialRawBackfill(t *testing.T) {
	const raw = "Subject: raw subject\r\nContent-Type: multipart/alternative; boundary=x\r\n\r\n" +
		"--x\r\nContent-Type: text/plain\r\n\r\nhello\r\n" +
		"--x\r\nContent-Type: text/html\r\n\r\n<p>hello</p>\r\n--x--\r\n"
	const textToHTMLWrapper = `<div style="font-family: monospace; white-space: pre-wrap; word-wrap: break-word;">hello</div>`

	for _, tc := range []struct{ name, body, html string }{
		{"stored_text_missing_html", "hello", ""},
		{"stored_html_missing_text", "", "<p>hello</p>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, db := newTestEnv(t)
			req := defaultRequest(raw)
			req.Body, req.HTMLBody = tc.body, tc.html
			row, err := db.SaveEmail(&req)
			if err != nil {
				t.Fatal(err)
			}

			first := getDetail(t, s, row.ID)
			if first.Body != "hello" {
				t.Errorf("detail body = %q, want %q", first.Body, "hello")
			}
			if first.HTMLBody != "<p>hello</p>" {
				t.Errorf("detail html_body = %q, want raw HTML %q", first.HTMLBody, "<p>hello</p>")
			}
			if first.HTMLBody == textToHTMLWrapper {
				t.Errorf("detail html_body is a textToHTML wrapper, want raw HTML")
			}
			if first.Subject != "raw subject" {
				t.Errorf("detail subject = %q, want raw subject", first.Subject)
			}

			// 读取路径只改返回值副本：两次 GET 必须一致。
			if second := getDetail(t, s, row.ID); second != first {
				t.Errorf("repeated detail read changed: first=%+v second=%+v", first, second)
			}

			if got := getList(t, s).Emails[0].Content; got != "hello" {
				t.Errorf("list content = %q, want %q", got, "hello")
			}

			status, body := doRequest(t, http.MethodGet, s.URL+"/admin/api/emails", loginAdmin(t, s), nil)
			if status != http.StatusOK {
				t.Fatalf("GET /admin/api/emails status = %d, body = %s", status, body)
			}
			var adminList adminEmailListResponse
			if err := json.Unmarshal(body, &adminList); err != nil {
				t.Fatalf("decode admin list: %v (body=%s)", err, body)
			}
			if len(adminList.Emails) != 1 || adminList.Emails[0].Body != "hello" {
				t.Fatalf("admin list = %+v, want body %q", adminList.Emails, "hello")
			}
			if adminList.Emails[0].HTMLBody != "<p>hello</p>" {
				t.Errorf("admin list html_body = %q, want %q", adminList.Emails[0].HTMLBody, "<p>hello</p>")
			}
		})
	}
}

// TestReviewHistoricalTextOnlyFallback 验证 raw 只有 text part、存储 body 非空且
// html 为空的历史行仍补齐展示 HTML，防止展示回退被误删。
func TestReviewHistoricalTextOnlyFallback(t *testing.T) {
	const wantHTML = `<div style="font-family: monospace; white-space: pre-wrap; word-wrap: break-word;">hello</div>`

	s, db := newTestEnv(t)
	req := defaultRequest("Content-Type: text/plain\r\n\r\nhello")
	req.Body = "hello"
	row, err := db.SaveEmail(&req)
	if err != nil {
		t.Fatal(err)
	}

	if got := getDetail(t, s, row.ID).HTMLBody; got != wantHTML {
		t.Errorf("detail html_body = %q, want textToHTML fallback", got)
	}

	status, body := doRequest(t, http.MethodGet, s.URL+"/admin/api/emails", loginAdmin(t, s), nil)
	if status != http.StatusOK {
		t.Fatalf("GET /admin/api/emails status = %d, body = %s", status, body)
	}
	var adminList adminEmailListResponse
	if err := json.Unmarshal(body, &adminList); err != nil {
		t.Fatalf("decode admin list: %v (body=%s)", err, body)
	}
	if len(adminList.Emails) != 1 || adminList.Emails[0].HTMLBody != wantHTML {
		t.Fatalf("admin list html_body = %+v, want textToHTML fallback", adminList.Emails)
	}
}

// TestReviewHistoricalRawWithoutTextPart 验证 raw 没有 text part 时，不会把未知
// 来源的 body 当纯文本包装，也不会用另一栏凑数。
func TestReviewHistoricalRawWithoutTextPart(t *testing.T) {
	const wrapperPrefix = `<div style="font-family: monospace;`

	for _, tc := range []struct{ name, raw, wantHTML string }{
		{
			name:     "html_only_raw",
			raw:      "Content-Type: text/html\r\n\r\n<p>raw</p>",
			wantHTML: "<p>raw</p>",
		},
		{
			name: "attachment_only_raw",
			raw: "Content-Type: multipart/mixed; boundary=x\r\n\r\n" +
				"--x\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=a.txt\r\n\r\nignored\r\n--x--\r\n",
			wantHTML: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, db := newTestEnv(t)
			req := defaultRequest(tc.raw)
			req.Body = "stored body"
			if _, err := db.SaveEmail(&req); err != nil {
				t.Fatal(err)
			}

			// 管理端列表只走 normalizeStoredEmail，没有详情侧的 declaredPlainText 回退。
			status, body := doRequest(t, http.MethodGet, s.URL+"/admin/api/emails", loginAdmin(t, s), nil)
			if status != http.StatusOK {
				t.Fatalf("GET /admin/api/emails status = %d, body = %s", status, body)
			}
			var adminList adminEmailListResponse
			if err := json.Unmarshal(body, &adminList); err != nil {
				t.Fatalf("decode admin list: %v (body=%s)", err, body)
			}
			if len(adminList.Emails) != 1 {
				t.Fatalf("admin list has %d rows, want 1", len(adminList.Emails))
			}
			if got := adminList.Emails[0].Body; got != "stored body" {
				t.Errorf("admin list body = %q, want stored body", got)
			}
			if got := adminList.Emails[0].HTMLBody; got != tc.wantHTML {
				t.Errorf("admin list html_body = %q, want %q", got, tc.wantHTML)
			}
			if strings.HasPrefix(adminList.Emails[0].HTMLBody, wrapperPrefix) {
				t.Errorf("admin list html_body wrapped unknown body in textToHTML")
			}
		})
	}
}

// TestReviewHistoricalBrokenRaw 验证 raw 损坏时读取不 panic、不清空已存储字段。
func TestReviewHistoricalBrokenRaw(t *testing.T) {
	s, db := newTestEnv(t)
	req := defaultRequest("Content-Type: multipart/alternative; boundary=x\r\n\r\n--x\r\nContent-Type: text/plain\r\n\r\nhello")
	req.Subject = "stored subject"
	req.Body = "stored body"
	row, err := db.SaveEmail(&req)
	if err != nil {
		t.Fatal(err)
	}

	d := getDetail(t, s, row.ID)
	if d.Body != "stored body" || d.Subject != "stored subject" {
		t.Errorf("broken raw cleared stored fields: body=%q subject=%q", d.Body, d.Subject)
	}

	status, body := doRequest(t, http.MethodGet, s.URL+"/admin/api/emails", loginAdmin(t, s), nil)
	if status != http.StatusOK {
		t.Fatalf("GET /admin/api/emails status = %d, body = %s", status, body)
	}
	var adminList adminEmailListResponse
	if err := json.Unmarshal(body, &adminList); err != nil {
		t.Fatalf("decode admin list: %v (body=%s)", err, body)
	}
	if len(adminList.Emails) != 1 || adminList.Emails[0].Body != "stored body" || adminList.Emails[0].Subject != "stored subject" {
		t.Fatalf("broken raw admin list = %+v, want stored fields", adminList.Emails)
	}
}
