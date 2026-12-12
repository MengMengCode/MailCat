package handlers_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"mailcat/internal/database"
	"mailcat/internal/models"
	"mailcat/internal/router"

	"golang.org/x/net/html"
)

const (
	testAPIToken      = "test-api-token"
	testAdminPassword = "test-admin-password"
)

type emailListItem struct {
	ID         int       `json:"id"`
	From       string    `json:"from"`
	To         string    `json:"to"`
	Subject    string    `json:"subject"`
	Content    string    `json:"content"`
	ReceivedAt time.Time `json:"received_at"`
}

type emailListResponse struct {
	Emails []emailListItem `json:"emails"`
	Total  int             `json:"total"`
	Page   int             `json:"page"`
	Limit  int             `json:"limit"`
}

type emailDetailResponse struct {
	ID       int    `json:"id"`
	From     string `json:"from"`
	To       string `json:"to"`
	Subject  string `json:"subject"`
	Body     string `json:"body"`
	HTMLBody string `json:"html_body"`
	Headers  string `json:"headers"`
}

type adminEmailListResponse struct {
	Emails []models.Email `json:"emails"`
	Total  int            `json:"total"`
}

func newTestEnv(t *testing.T) (*httptest.Server, *database.DB) {
	t.Helper()

	db, err := database.NewDB(filepath.Join(t.TempDir(), "mailcat-test.db"))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	server := httptest.NewServer(router.SetupRouter(db, testAPIToken, testAdminPassword))
	t.Cleanup(server.Close)

	return server, db
}

func doRequest(t *testing.T, method, url string, headers map[string]string, payload interface{}) (int, []byte) {
	t.Helper()

	var reader io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal request payload: %v", err)
		}
		reader = bytes.NewReader(data)
	}

	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("create request: %v", err)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return resp.StatusCode, body
}

func apiHeaders() map[string]string {
	return map[string]string{
		"Content-Type":  "application/json",
		"Authorization": "Bearer " + testAPIToken,
	}
}

func createEmail(t *testing.T, server *httptest.Server, request models.EmailRequest) int {
	t.Helper()

	status, body := doRequest(t, http.MethodPost, server.URL+"/api/v1/emails", apiHeaders(), request)
	if status != http.StatusCreated {
		t.Fatalf("POST /api/v1/emails status = %d, body = %s", status, body)
	}

	var response struct {
		Email models.Email `json:"email"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decode create response: %v (body=%s)", err, body)
	}
	return response.Email.ID
}

func getList(t *testing.T, server *httptest.Server) emailListResponse {
	t.Helper()

	status, body := doRequest(t, http.MethodGet, server.URL+"/api/v1/emails", apiHeaders(), nil)
	if status != http.StatusOK {
		t.Fatalf("GET /api/v1/emails status = %d, body = %s", status, body)
	}
	var response emailListResponse
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decode list response: %v (body=%s)", err, body)
	}
	return response
}

func getDetail(t *testing.T, server *httptest.Server, id int) emailDetailResponse {
	t.Helper()

	status, body := doRequest(t, http.MethodGet, fmt.Sprintf("%s/api/v1/emails/%d", server.URL, id), apiHeaders(), nil)
	if status != http.StatusOK {
		t.Fatalf("GET /api/v1/emails/%d status = %d, body = %s", id, status, body)
	}
	var response emailDetailResponse
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decode detail response: %v (body=%s)", err, body)
	}
	return response
}

func loginAdmin(t *testing.T, server *httptest.Server) map[string]string {
	t.Helper()

	passwordHash := sha256.Sum256([]byte(testAdminPassword))
	loginPayload := map[string]string{"password": fmt.Sprintf("%x", passwordHash)}
	status, body := doRequest(t, http.MethodPost, server.URL+"/admin/login", map[string]string{"Content-Type": "application/json"}, loginPayload)
	if status != http.StatusOK {
		t.Fatalf("POST /admin/login status = %d, body = %s", status, body)
	}
	var loginResponse struct {
		Session string `json:"session"`
	}
	if err := json.Unmarshal(body, &loginResponse); err != nil || loginResponse.Session == "" {
		t.Fatalf("decode login response: %v (body=%s)", err, body)
	}

	return map[string]string{"X-Admin-Session": loginResponse.Session}
}

// mimeDoc 用 CRLF 拼接行，模拟真实 MIME 报文。
func mimeDoc(lines ...string) string {
	return strings.Join(lines, "\r\n")
}

func defaultRequest(raw string) models.EmailRequest {
	return models.EmailRequest{
		From:     "sender@example.com",
		To:       "receiver@example.com",
		RawEmail: raw,
	}
}

var qpResidual = regexp.MustCompile(`=[0-9A-Fa-f]{2}`)

func TestEmailDecoding(t *testing.T) {
	const (
		htmlOnlyExpected = `<html><body><p>你好，世界</p><a href="https://example.com/a?b=1">链接</a></body></html>`
		altHTMLEexpected = `<html><body><a href="https://example.com/search?q=mailcat&lang=zh">搜索</a></body></html>`
		nestedHTML       = `<html><body><p>你好</p><img src="cid:img0"></body></html>`
	)

	tests := []struct {
		name             string
		request          models.EmailRequest
		wantSubject      string
		wantListContent  string
		wantBody         string
		wantHTML         string
		exactHTML        bool
		htmlContains     []string
		htmlExcludes     []string
		forbidQPResidual bool
	}{
		{
			name: "html only quoted printable",
			request: func() models.EmailRequest {
				raw := mimeDoc(
					"From: =?UTF-8?B?5Y+R5Lu25Lq6?= <sender@example.com>",
					"To: receiver@example.com",
					"Subject: =?UTF-8?B?5rWL6K+V5Li76aKY?=",
					"MIME-Version: 1.0",
					"Content-Type: text/html; charset=UTF-8",
					"Content-Transfer-Encoding: quoted-printable",
					"",
					`<html><body><p>=E4=BD=A0=E5=A5=BD=EF=BC=8C=E4=B8=96=E7=95=8C</p><a href=3D"https://example.com/a?b=3D1">=E9=93=BE=E6=8E=A5</a></body></html>`,
				)
				req := defaultRequest(raw)
				// 模拟旧 Worker 的兼容字段：raw 存在时服务端必须以 raw 为准。
				req.Subject = "=?UTF-8?B?5rWL6K+V5Li76aKY?="
				req.Body = `<html><body><p>=E4=BD=A0=E5=A5=BD=EF=BC=8C=E4=B8=96=E7=95=8C</p><a href=3D"https://example.com/a?b=3D1">=E9=93=BE=E6=8E=A5</a></body></html>`
				return req
			}(),
			wantSubject:      "测试主题",
			wantListContent:  htmlOnlyExpected,
			wantBody:         htmlOnlyExpected,
			wantHTML:         htmlOnlyExpected,
			exactHTML:        true,
			forbidQPResidual: true,
		},
		{
			name: "multipart alternative per part quoted printable",
			request: func() models.EmailRequest {
				raw := mimeDoc(
					"From: sender@example.com",
					"To: receiver@example.com",
					"Subject: multipart 主题",
					"MIME-Version: 1.0",
					`Content-Type: multipart/alternative; boundary="boundary42"`,
					"Content-Transfer-Encoding: 7bit",
					"",
					"--boundary42",
					"Content-Type: text/plain; charset=UTF-8",
					"Content-Transfer-Encoding: quoted-printable",
					"",
					"=E4=BD=A0=E5=A5=BD=EF=BC=8C=E8=BF=99=E6=98=AF=E7=BA=AF=E6=96=87=E6=9C=AC=E3=",
					"=80=82",
					"--boundary42",
					"Content-Type: text/html; charset=UTF-8",
					"Content-Transfer-Encoding: quoted-printable",
					"",
					`<html><body><a href=3D"https://example.com/search?q=3Dmailcat&lang=3Dzh">=E6=90=9C=E7=B4=A2</a></body></html>`,
					"--boundary42--",
				)
				return defaultRequest(raw)
			}(),
			wantSubject:      "multipart 主题",
			wantListContent:  "你好，这是纯文本。",
			wantBody:         "你好，这是纯文本。",
			wantHTML:         altHTMLEexpected,
			exactHTML:        true,
			forbidQPResidual: true,
		},
		{
			name: "soft line breaks crlf and lf",
			request: defaultRequest(mimeDoc(
				"From: sender@example.com",
				"To: receiver@example.com",
				"Subject: soft break",
				"Content-Type: text/html; charset=UTF-8",
				"Content-Transfer-Encoding: quoted-printable",
				"",
				"<p>=E4=BD=A0=\r\n=E5=A5=BD</p>",
				"<p>=E4=B8=96=\n=E7=95=8C</p>",
			)),
			wantSubject:     "soft break",
			wantListContent: "<p>你好</p>\r\n<p>世界</p>",
			wantBody:        "<p>你好</p>\r\n<p>世界</p>",
			wantHTML:        "<p>你好</p>\r\n<p>世界</p>",
			exactHTML:       true,
			htmlExcludes:    []string{"=<br>", "�", "=\r\n", "=\n"},
		},
		{
			name: "pure chinese quoted printable without literal equals",
			request: func() models.EmailRequest {
				encoded := "=E4=BD=A0=E5=A5=BD=EF=BC=8C=E4=B8=96=E7=95=8C"
				req := defaultRequest(mimeDoc(
					"From: sender@example.com",
					"To: receiver@example.com",
					"Subject: pure chinese",
					"Content-Type: text/plain; charset=UTF-8",
					"Content-Transfer-Encoding: quoted-printable",
					"",
					encoded,
				))
				req.Body = encoded
				return req
			}(),
			wantSubject:     "pure chinese",
			wantListContent: "你好，世界",
			wantBody:        "你好，世界",
			htmlContains:    []string{"你好，世界"},
			htmlExcludes:    []string{"=E4", "=BD"},
		},
		{
			name: "quoted printable html with only equals sign feature",
			request: func() models.EmailRequest {
				encoded := `<a href=3D"/x?a=3D1">link</a>`
				req := defaultRequest(mimeDoc(
					"From: sender@example.com",
					"To: receiver@example.com",
					"Subject: equals only",
					"Content-Type: text/html; charset=UTF-8",
					"Content-Transfer-Encoding: quoted-printable",
					"",
					encoded,
				))
				req.Body = encoded
				return req
			}(),
			wantSubject:      "equals only",
			wantListContent:  `<a href="/x?a=1">link</a>`,
			wantBody:         `<a href="/x?a=1">link</a>`,
			wantHTML:         `<a href="/x?a=1">link</a>`,
			exactHTML:        true,
			forbidQPResidual: true,
		},
		{
			name: "decoded text with literal equals sequences is not decoded again",
			request: func() models.EmailRequest {
				req := defaultRequest(mimeDoc(
					"From: sender@example.com",
					"To: receiver@example.com",
					"Subject: literal equals",
					"Content-Type: text/plain; charset=UTF-8",
					"Content-Transfer-Encoding: quoted-printable",
					"",
					"a=3D3D b=3D20",
				))
				// 已经解码过的正文被重复提交时，不得再次解码。
				req.Body = "a=3D b=20"
				return req
			}(),
			wantSubject:     "literal equals",
			wantListContent: "a=3D b=20",
			wantBody:        "a=3D b=20",
			htmlContains:    []string{"a=3D b=20"},
			htmlExcludes:    []string{"a= b= "},
		},
		{
			name: "non raw declared quoted printable plain text",
			request: models.EmailRequest{
				From:    "sender@example.com",
				To:      "receiver@example.com",
				Subject: "declared qp",
				Body:    "a=3D3Db",
				Headers: map[string]string{
					"content-type":              "text/plain; charset=UTF-8",
					"content-transfer-encoding": "quoted-printable",
				},
			},
			wantSubject:     "declared qp",
			wantListContent: "a=3Db",
			wantBody:        "a=3Db",
			htmlContains:    []string{"a=3Db"},
			htmlExcludes:    []string{"a=3D3Db"},
		},
		{
			name: "non raw quoted printable html in body",
			request: models.EmailRequest{
				From:    "sender@example.com",
				To:      "receiver@example.com",
				Subject: "qp html body",
				Body:    "<p>=E4=BD=A0=E5=A5=BD</p>",
				Headers: map[string]string{
					"content-type":              "text/html; charset=UTF-8",
					"content-transfer-encoding": "quoted-printable",
				},
			},
			wantSubject:     "qp html body",
			wantListContent: "<p>你好</p>",
			wantBody:        "<p>你好</p>",
			wantHTML:        "<p>你好</p>",
			exactHTML:       true,
			htmlExcludes:    []string{"font-family: monospace", "=E4"},
		},
		{
			name: "non raw declared base64 plain text",
			request: models.EmailRequest{
				From:    "sender@example.com",
				To:      "receiver@example.com",
				Subject: "declared base64",
				Body:    "5L2g5aW977yM57qv\n5paH5pys",
				Headers: map[string]string{
					"Content-Type":              "text/plain; charset=UTF-8",
					"Content-Transfer-Encoding": "base64",
				},
			},
			wantSubject:     "declared base64",
			wantListContent: "你好，纯文本",
			wantBody:        "你好，纯文本",
			htmlContains:    []string{"你好，纯文本"},
		},
		{
			name: "multipart ignores outer transfer encoding",
			request: defaultRequest(mimeDoc(
				"From: sender@example.com",
				"To: receiver@example.com",
				"Subject: outer cte",
				`Content-Type: multipart/alternative; boundary="outer"`,
				// 外层 CTE 不适用于子 part；各 part 的 QP 必须按自身声明解码。
				"Content-Transfer-Encoding: base64",
				"",
				"--outer",
				"Content-Type: text/plain; charset=UTF-8",
				"Content-Transfer-Encoding: quoted-printable",
				"",
				"=E4=BD=A0=E5=A5=BD",
				"--outer",
				"Content-Type: text/html; charset=UTF-8",
				"Content-Transfer-Encoding: quoted-printable",
				"",
				"<p>=E4=BD=A0=E5=A5=BD</p>",
				"--outer--",
			)),
			wantSubject:     "outer cte",
			wantListContent: "你好",
			wantBody:        "你好",
			wantHTML:        "<p>你好</p>",
			exactHTML:       true,
		},
		{
			name: "nested multipart related with base64 parts",
			request: defaultRequest(mimeDoc(
				"From: sender@example.com",
				"To: receiver@example.com",
				"Subject: nested multipart",
				"MIME-Version: 1.0",
				`Content-Type: multipart/mixed; boundary="mix"`,
				"",
				"--mix",
				`Content-Type: multipart/related; boundary="rel"`,
				"",
				"--rel",
				"Content-Type: text/html; charset=UTF-8",
				"Content-Transfer-Encoding: base64",
				"",
				"PGh0bWw+PGJvZHk+PHA+5L2g5aW9PC9wPjxpbWcg",
				"c3JjPSJjaWQ6aW1nMCI+PC9ib2R5PjwvaHRtbD4=",
				"--rel",
				"Content-Type: image/png",
				`Content-Disposition: inline; filename="x.png"`,
				"Content-Transfer-Encoding: base64",
				"",
				"iVBORw0KGgo=",
				"--rel--",
				"--mix",
				"Content-Type: text/plain; charset=UTF-8",
				`Content-Disposition: attachment; filename="notes.txt"`,
				"",
				"SHOULD_NOT_APPEAR",
				"--mix",
				"Content-Type: text/plain; charset=UTF-8",
				"Content-Transfer-Encoding: base64",
				"",
				"5L2g5aW977yM57qv5paH5pys",
				"--mix--",
			)),
			wantSubject:     "nested multipart",
			wantListContent: "你好，纯文本",
			wantBody:        "你好，纯文本",
			wantHTML:        nestedHTML,
			exactHTML:       true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server, _ := newTestEnv(t)
			id := createEmail(t, server, test.request)

			list := getList(t, server)
			if len(list.Emails) != 1 {
				t.Fatalf("list returned %d emails, want 1", len(list.Emails))
			}
			item := list.Emails[0]
			if item.ID != id {
				t.Fatalf("list email id = %d, want %d", item.ID, id)
			}
			if item.Subject != test.wantSubject {
				t.Errorf("list subject = %q, want %q", item.Subject, test.wantSubject)
			}
			if item.Content != test.wantListContent {
				t.Errorf("list content = %q, want %q", item.Content, test.wantListContent)
			}

			detail := getDetail(t, server, id)
			if detail.Subject != test.wantSubject {
				t.Errorf("detail subject = %q, want %q", detail.Subject, test.wantSubject)
			}
			if detail.Body != test.wantBody {
				t.Errorf("detail body = %q, want %q", detail.Body, test.wantBody)
			}

			if test.exactHTML {
				if detail.HTMLBody != test.wantHTML {
					t.Errorf("detail html_body = %q, want %q", detail.HTMLBody, test.wantHTML)
				}
			}
			for _, want := range test.htmlContains {
				if !strings.Contains(detail.HTMLBody, want) {
					t.Errorf("detail html_body = %q, want it to contain %q", detail.HTMLBody, want)
				}
			}
			for _, unwanted := range test.htmlExcludes {
				if strings.Contains(detail.HTMLBody, unwanted) {
					t.Errorf("detail html_body = %q, must not contain %q", detail.HTMLBody, unwanted)
				}
			}
			if test.forbidQPResidual && qpResidual.MatchString(detail.HTMLBody) {
				t.Errorf("detail html_body = %q, contains residual quoted-printable escape", detail.HTMLBody)
			}
			if test.exactHTML && strings.HasPrefix(strings.TrimSpace(test.wantHTML), "<html") {
				if _, err := html.Parse(strings.NewReader(detail.HTMLBody)); err != nil {
					t.Errorf("detail html_body is not parseable HTML: %v", err)
				}
			}

			// 读取必须幂等：重复 GET 不能因解码/嗅探改变结果。
			again := getDetail(t, server, id)
			if again.Body != detail.Body || again.HTMLBody != detail.HTMLBody || again.Subject != detail.Subject {
				t.Errorf("detail changed between GETs: first=%+v second=%+v", detail, again)
			}
		})
	}
}

func TestSubjectDecoding(t *testing.T) {
	tests := []struct {
		name        string
		rawSubject  string
		wantSubject string
	}{
		{
			name:        "rfc2047 base64 utf8",
			rawSubject:  "=?UTF-8?B?5L2g5aW977yM5Li76aKY?=",
			wantSubject: "你好，主题",
		},
		{
			name:        "rfc2047 quoted printable utf8",
			rawSubject:  "=?UTF-8?Q?hello_=E4=BD=A0=E5=A5=BD?=",
			wantSubject: "hello 你好",
		},
		{
			name:        "plain subject",
			rawSubject:  "普通主题",
			wantSubject: "普通主题",
		},
		{
			// GB2312 的预期依赖 CharsetReader（golang.org/x/net/html/charset）；
			// 若实现未注册字符集解码器，此处会返回原文。
			name:        "gb2312 base64",
			rawSubject:  "=?GB2312?B?xOO6ww==?=",
			wantSubject: "你好",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server, _ := newTestEnv(t)
			id := createEmail(t, server, models.EmailRequest{
				From:    "sender@example.com",
				To:      "receiver@example.com",
				Subject: test.rawSubject,
				Body:    "body",
				Headers: map[string]string{"content-type": "text/plain; charset=UTF-8"},
			})

			list := getList(t, server)
			if len(list.Emails) != 1 {
				t.Fatalf("list returned %d emails, want 1", len(list.Emails))
			}
			if got := list.Emails[0].Subject; got != test.wantSubject {
				t.Errorf("list subject = %q, want %q", got, test.wantSubject)
			}

			detail := getDetail(t, server, id)
			if detail.Subject != test.wantSubject {
				t.Errorf("detail subject = %q, want %q", detail.Subject, test.wantSubject)
			}
		})
	}
}

func TestAdminListUsesDecodedSubject(t *testing.T) {
	server, _ := newTestEnv(t)

	createEmail(t, server, models.EmailRequest{
		From:    "sender@example.com",
		To:      "receiver@example.com",
		Subject: "=?UTF-8?B?5L2g5aW977yM5Li76aKY?=",
		Body:    "hello",
		Headers: map[string]string{"content-type": "text/plain; charset=UTF-8"},
	})

	headers := loginAdmin(t, server)
	status, body := doRequest(t, http.MethodGet, server.URL+"/admin/api/emails", headers, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /admin/api/emails status = %d, body = %s", status, body)
	}
	var response adminEmailListResponse
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decode admin list response: %v (body=%s)", err, body)
	}
	if len(response.Emails) != 1 {
		t.Fatalf("admin list returned %d emails, want 1", len(response.Emails))
	}
	if got := response.Emails[0].Subject; got != "你好，主题" {
		t.Errorf("admin list subject = %q, want %q", got, "你好，主题")
	}
	if got := response.Emails[0].Body; got != "hello" {
		t.Errorf("admin list body = %q, want %q", got, "hello")
	}
}

// TestLegacyRowsAreNotSniffed 验证读取路径不再根据内容特征猜测编码：
// 旧行即使看起来像 base64 或 Quoted-Printable，也原样返回。
func TestLegacyRowsAreNotSniffed(t *testing.T) {
	server, db := newTestEnv(t)

	base64Looking, err := db.SaveEmail(&models.EmailRequest{
		From:    "legacy@example.com",
		To:      "receiver@example.com",
		Subject: "legacy base64 looking",
		Body:    "test",
		Headers: map[string]string{"content-type": "text/plain; charset=UTF-8"},
	})
	if err != nil {
		t.Fatalf("save legacy base64-looking email: %v", err)
	}

	qpLooking, err := db.SaveEmail(&models.EmailRequest{
		From:    "legacy@example.com",
		To:      "receiver@example.com",
		Subject: "legacy qp looking",
		Body:    "a=3D b=20",
		Headers: map[string]string{"content-type": "text/plain; charset=UTF-8"},
	})
	if err != nil {
		t.Fatalf("save legacy qp-looking email: %v", err)
	}

	detail := getDetail(t, server, base64Looking.ID)
	if detail.Body != "test" {
		t.Errorf("legacy base64-looking body = %q, want %q", detail.Body, "test")
	}
	if !strings.Contains(detail.HTMLBody, "test") {
		t.Errorf("legacy base64-looking html_body = %q, want it to contain %q", detail.HTMLBody, "test")
	}

	detail = getDetail(t, server, qpLooking.ID)
	if detail.Body != "a=3D b=20" {
		t.Errorf("legacy qp-looking body = %q, want %q", detail.Body, "a=3D b=20")
	}
}

// TestReceiveRejectsMalformedEmail 验证 MIME 解析或声明的 CTE 解码失败时返回 400，
// 并且不会把不可信内容入库。
func TestReceiveRejectsMalformedEmail(t *testing.T) {
	tests := []struct {
		name    string
		request models.EmailRequest
	}{
		{
			name:    "multipart missing closing boundary",
			request: defaultRequest("Content-Type: multipart/alternative; boundary=x\r\n\r\n--x\r\nContent-Type: text/plain\r\n\r\nhello"),
		},
		{
			name:    "multipart truncated part",
			request: defaultRequest("Content-Type: multipart/mixed; boundary=x\r\n\r\n--x\r\nContent-Type: text/plain\r\n\r\nhello\r\n--x"),
		},
		{
			name:    "multipart missing boundary parameter",
			request: defaultRequest("Content-Type: multipart/mixed\r\n\r\n--x\r\nContent-Type: text/plain\r\n\r\nhello\r\n--x--"),
		},
		{
			name:    "invalid base64 part",
			request: defaultRequest("Content-Type: text/plain\r\nContent-Transfer-Encoding: base64\r\n\r\n!!!not-base64!!!"),
		},
		{
			name:    "unknown transfer encoding",
			request: defaultRequest("Content-Type: text/plain\r\nContent-Transfer-Encoding: x-uuencode\r\n\r\nhello"),
		},
		{
			name: "non raw invalid declared base64",
			request: models.EmailRequest{
				From:    "sender@example.com",
				To:      "receiver@example.com",
				Subject: "bad base64",
				Body:    "!!!not-base64!!!",
				Headers: map[string]string{
					"content-type":              "text/plain; charset=UTF-8",
					"content-transfer-encoding": "base64",
				},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server, db := newTestEnv(t)

			status, body := doRequest(t, http.MethodPost, server.URL+"/api/v1/emails", apiHeaders(), test.request)
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d, body = %s", status, http.StatusBadRequest, body)
			}
			if !strings.Contains(string(body), `"error":"Failed to decode email"`) {
				t.Errorf("response body = %s, want error Failed to decode email", body)
			}

			list, err := db.GetEmails(1, 10)
			if err != nil {
				t.Fatalf("get emails: %v", err)
			}
			if list.Total != 0 {
				t.Errorf("rejected email was stored: total = %d", list.Total)
			}
		})
	}
}
