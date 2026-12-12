package handlers_test

import (
	"net/http"
	"strings"
	"testing"

	"mailcat/internal/models"
)

// TestNonTextSinglePartProducesNoBody 验证单 part 非文本内容不进入正文或 textToHTML。
func TestNonTextSinglePartProducesNoBody(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		cte         string
		body        string
	}{
		{name: "pdf base64", contentType: "application/pdf", cte: "base64", body: "JVBERi0xLjQK"},
		{name: "png base64", contentType: "image/png", cte: "base64", body: "iVBORw0KGgo="},
		{name: "octet stream", contentType: "application/octet-stream", cte: "base64", body: "AAECAwQ="},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server, db := newTestEnv(t)
			raw := "From: sender@example.com\r\nTo: receiver@example.com\r\nSubject: non-text\r\n" +
				"Content-Type: " + test.contentType + "\r\nContent-Transfer-Encoding: " + test.cte + "\r\n\r\n" + test.body
			id := createEmail(t, server, defaultRequest(raw))

			detail := getDetail(t, server, id)
			if detail.Body != "" || detail.HTMLBody != "" {
				t.Errorf("non-text part produced body=%q html=%q, want empty", detail.Body, detail.HTMLBody)
			}
			list := getList(t, server)
			if len(list.Emails) != 1 || list.Emails[0].Content != "" {
				t.Errorf("non-text list content = %+v, want empty", list.Emails)
			}

			// 原始报文仍应保存。
			stored, err := db.GetEmailByID(id)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(stored.RawEmail, test.body) {
				t.Errorf("raw email was not preserved: %q", stored.RawEmail)
			}
		})
	}
}

// TestAttachmentPartsProduceNoBody 验证单 part 与 multipart 中的附件（含 text/*）
// 都被跳过；嵌套 multipart 的附件父节点整棵子树跳过。
func TestAttachmentPartsProduceNoBody(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "single part text attachment",
			raw: "Content-Type: text/plain\r\nContent-Disposition: attachment; filename=a.txt\r\n\r\n" +
				"SHOULD_NOT_APPEAR",
			want: "",
		},
		{
			name: "single part html attachment",
			raw: "Content-Type: text/html\r\nContent-Disposition: attachment; filename=a.html\r\n\r\n" +
				"<p>SHOULD_NOT_APPEAR</p>",
			want: "",
		},
		{
			name: "multipart text plus attachment",
			raw: "Content-Type: multipart/mixed; boundary=x\r\n\r\n" +
				"--x\r\nContent-Type: text/plain\r\n\r\nhello\r\n" +
				"--x\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=a.txt\r\n\r\nSHOULD_NOT_APPEAR\r\n" +
				"--x--\r\n",
			want: "hello",
		},
		{
			name: "nested multipart attachment subtree is skipped",
			raw: "Content-Type: multipart/mixed; boundary=outer\r\n\r\n" +
				"--outer\r\nContent-Type: multipart/alternative; boundary=inner\r\n" +
				"Content-Disposition: attachment; filename=attached.eml\r\n\r\n" +
				"--inner\r\nContent-Type: text/plain\r\n\r\nSHOULD_NOT_APPEAR\r\n--inner--\r\n" +
				"--outer\r\nContent-Type: text/plain\r\n\r\nhello\r\n" +
				"--outer--\r\n",
			want: "hello",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server, _ := newTestEnv(t)
			id := createEmail(t, server, defaultRequest(test.raw))

			detail := getDetail(t, server, id)
			if detail.Body != test.want {
				t.Errorf("detail body = %q, want %q", detail.Body, test.want)
			}
			if strings.Contains(detail.Body, "SHOULD_NOT_APPEAR") || strings.Contains(detail.HTMLBody, "SHOULD_NOT_APPEAR") {
				t.Errorf("attachment content leaked into body: body=%q html=%q", detail.Body, detail.HTMLBody)
			}
			if test.want == "" {
				if detail.HTMLBody != "" {
					t.Errorf("attachment-only html_body = %q, want empty", detail.HTMLBody)
				}
				if strings.Contains(detail.HTMLBody, "font-family: monospace") {
					t.Errorf("attachment-only html_body was wrapped by textToHTML: %q", detail.HTMLBody)
				}
			}
		})
	}
}

// TestTextBodyStillWrappedAndHTMLOnlyUnchanged 验证附件/字符集改动没有影响原有正文行为。
func TestTextBodyStillWrappedAndHTMLOnlyUnchanged(t *testing.T) {
	server, _ := newTestEnv(t)

	textID := createEmail(t, server, defaultRequest("Content-Type: text/plain\r\n\r\nhello"))
	textDetail := getDetail(t, server, textID)
	const wantWrapper = `<div style="font-family: monospace; white-space: pre-wrap; word-wrap: break-word;">hello</div>`
	if textDetail.HTMLBody != wantWrapper {
		t.Errorf("text html_body = %q, want %q", textDetail.HTMLBody, wantWrapper)
	}

	htmlID := createEmail(t, server, defaultRequest("Content-Type: text/html\r\n\r\n<p>hello</p>"))
	htmlDetail := getDetail(t, server, htmlID)
	if htmlDetail.Body != "<p>hello</p>" || htmlDetail.HTMLBody != "<p>hello</p>" {
		t.Errorf("html-only body=%q html=%q, want raw HTML", htmlDetail.Body, htmlDetail.HTMLBody)
	}
}

// TestNonRawAttachmentClearsBody 验证无 raw 的请求若声明附件/非文本，也不会生成正文。
func TestNonRawAttachmentClearsBody(t *testing.T) {
	server, db := newTestEnv(t)

	status, body := doRequest(t, http.MethodPost, server.URL+"/api/v1/emails", apiHeaders(), models.EmailRequest{
		From:     "sender@example.com",
		To:       "receiver@example.com",
		Subject:  "non-raw attachment",
		Body:     "SHOULD_NOT_APPEAR",
		HTMLBody: "<p>SHOULD_NOT_APPEAR</p>",
		Headers: map[string]string{
			"content-type":        "text/plain; charset=UTF-8",
			"content-disposition": `attachment; filename="a.txt"`,
		},
	})
	if status != 201 {
		t.Fatalf("POST status = %d, body = %s", status, body)
	}

	list, err := db.GetEmails(1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Emails) != 1 || list.Emails[0].Body != "" || list.Emails[0].HTMLBody != "" {
		t.Fatalf("non-raw attachment produced body=%+v, want empty", list.Emails)
	}
}
