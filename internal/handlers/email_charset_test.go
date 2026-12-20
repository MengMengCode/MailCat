package handlers_test

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	"mailcat/internal/models"
)

var gbkNiHao = []byte{0xC4, 0xE3, 0xBA, 0xC3} // GBK 编码的“你好”

// TestCharsetConversion 验证每个 part 在 CTE 解码后按自己的 charset 转为 UTF-8。
func TestCharsetConversion(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		cte         string
		body        string
		want        string
	}{
		{
			name:        "quoted printable gbk",
			contentType: "text/plain; charset=GBK",
			cte:         "quoted-printable",
			body:        "=C4=E3=BA=C3",
			want:        "你好",
		},
		{
			name:        "base64 gbk",
			contentType: "text/plain; charset=GBK",
			cte:         "base64",
			body:        base64.StdEncoding.EncodeToString(gbkNiHao),
			want:        "你好",
		},
		{
			name:        "gb2312 label",
			contentType: "text/plain; charset=GB2312",
			cte:         "quoted-printable",
			body:        "=C4=E3=BA=C3",
			want:        "你好",
		},
		{
			name:        "gb18030 label",
			contentType: "text/plain; charset=GB18030",
			cte:         "quoted-printable",
			body:        "=C4=E3=BA=C3",
			want:        "你好",
		},
		{
			name:        "utf-8 unchanged",
			contentType: "text/plain; charset=UTF-8",
			cte:         "8bit",
			body:        "你好",
			want:        "你好",
		},
		{
			name:        "ascii unchanged",
			contentType: "text/plain; charset=us-ascii",
			cte:         "7bit",
			body:        "plain ascii",
			want:        "plain ascii",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server, _ := newTestEnv(t)
			raw := "From: sender@example.com\r\nTo: receiver@example.com\r\nSubject: charset\r\n" +
				"Content-Type: " + test.contentType + "\r\nContent-Transfer-Encoding: " + test.cte + "\r\n\r\n" + test.body
			id := createEmail(t, server, defaultRequest(raw))

			detail := getDetail(t, server, id)
			if detail.Body != test.want {
				t.Errorf("detail body = %q, want %q", detail.Body, test.want)
			}
			if got := getList(t, server).Emails[0].Content; got != test.want {
				t.Errorf("list content = %q, want %q", got, test.want)
			}
		})
	}
}

// TestMultipartPartCharsets 验证同一封邮件中不同 charset 的 part 各自解码。
func TestMultipartPartCharsets(t *testing.T) {
	raw := strings.Join([]string{
		"From: sender@example.com",
		"To: receiver@example.com",
		"Subject: mixed charset",
		`Content-Type: multipart/alternative; boundary="b"`,
		"",
		"--b",
		"Content-Type: text/plain; charset=GBK",
		"Content-Transfer-Encoding: quoted-printable",
		"",
		"=C4=E3=BA=C3",
		"--b",
		"Content-Type: text/html; charset=GBK",
		"Content-Transfer-Encoding: base64",
		"",
		base64.StdEncoding.EncodeToString([]byte("<p>" + string(gbkNiHao) + "</p>")),
		"--b--",
		"",
	}, "\r\n")

	server, _ := newTestEnv(t)
	id := createEmail(t, server, defaultRequest(raw))

	detail := getDetail(t, server, id)
	if detail.Body != "你好" {
		t.Errorf("detail body = %q, want %q", detail.Body, "你好")
	}
	if detail.HTMLBody != "<p>你好</p>" {
		t.Errorf("detail html_body = %q, want %q", detail.HTMLBody, "<p>你好</p>")
	}
}

// TestUnknownCharsetRejected 验证未知 charset 不会被静默替换为 U+FFFD。
func TestUnknownCharsetRejected(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{
			name: "single part",
			raw:  "Content-Type: text/plain; charset=x-unknown\r\n\r\nhello",
		},
		{
			name: "multipart part",
			raw: "Content-Type: multipart/alternative; boundary=x\r\n\r\n" +
				"--x\r\nContent-Type: text/plain; charset=x-unknown\r\n\r\nhello\r\n--x--\r\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server, db := newTestEnv(t)
			status, body := doRequest(t, http.MethodPost, server.URL+"/api/v1/emails", apiHeaders(), defaultRequest(test.raw))
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d, body = %s", status, http.StatusBadRequest, body)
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

// TestHistoricalRawNonUTF8Bytes 验证非 UTF-8 原始字节可原样入库并在读取路径重新解析，
// 同时读取路径对未知 charset 保持容错（不使请求失败）。
func TestHistoricalRawNonUTF8Bytes(t *testing.T) {
	server, db := newTestEnv(t)

	raw := "Content-Type: text/plain; charset=GBK\r\nContent-Transfer-Encoding: 8bit\r\n\r\n" + string(gbkNiHao)
	row, err := db.SaveEmail(&models.EmailRequest{
		From:     "sender@example.com",
		To:       "receiver@example.com",
		Subject:  "historical gbk",
		RawEmail: raw,
	})
	if err != nil {
		t.Fatalf("save raw email: %v", err)
	}

	stored, err := db.GetEmailByID(row.ID)
	if err != nil {
		t.Fatalf("read stored email: %v", err)
	}
	if stored.RawEmail != raw {
		t.Fatalf("raw bytes were altered in storage: got %q, want %q", stored.RawEmail, raw)
	}

	detail := getDetail(t, server, row.ID)
	if detail.Body != "你好" {
		t.Errorf("detail body = %q, want %q", detail.Body, "你好")
	}
	if got := getList(t, server).Emails[0].Content; got != "你好" {
		t.Errorf("list content = %q, want %q", got, "你好")
	}

	broken := "Content-Type: text/plain; charset=x-unknown\r\n\r\n" + string(gbkNiHao)
	brokenRow, err := db.SaveEmail(&models.EmailRequest{
		From:     "sender@example.com",
		To:       "receiver@example.com",
		Subject:  "historical unknown",
		RawEmail: broken,
	})
	if err != nil {
		t.Fatalf("save unknown charset email: %v", err)
	}
	// 历史读取路径只记录解析失败，不因为未知 charset 让整个请求失败。
	brokenDetail := getDetail(t, server, brokenRow.ID)
	if brokenDetail.Subject != "historical unknown" {
		t.Errorf("broken raw detail subject = %q, want stored subject", brokenDetail.Subject)
	}
	if brokenDetail.Body != "" || brokenDetail.HTMLBody != "" {
		t.Errorf("broken raw produced body=%q html=%q, want empty", brokenDetail.Body, brokenDetail.HTMLBody)
	}
}
