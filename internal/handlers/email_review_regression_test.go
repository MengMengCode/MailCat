package handlers_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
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
