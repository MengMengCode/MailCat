package handlers_test

import (
	"encoding/base64"
	"net/http"
	"testing"

	"mailcat/internal/models"
)

// TestRawBase64Transport 验证 Worker 新的 raw_email_base64 字节传输格式：
// 非 UTF-8 8bit 字节不经 TextDecoder，服务端还原后按 charset 正确解码。
func TestRawBase64Transport(t *testing.T) {
	raw := "From: sender@example.com\r\nTo: receiver@example.com\r\nSubject: gbk transport\r\n" +
		"Content-Type: text/plain; charset=GBK\r\nContent-Transfer-Encoding: 8bit\r\n\r\n" + string(gbkNiHao)

	server, _ := newTestEnv(t)
	status, body := doRequest(t, http.MethodPost, server.URL+"/api/v1/emails", apiHeaders(), models.EmailRequest{
		From:             "sender@example.com",
		To:               "receiver@example.com",
		Subject:          "gbk transport",
		RawEmailBase64:   base64.StdEncoding.EncodeToString([]byte(raw)),
		RawEmailEncoding: "base64",
	})
	if status != http.StatusCreated {
		t.Fatalf("POST status = %d, want %d, body = %s", status, http.StatusCreated, body)
	}

	list := getList(t, server)
	if len(list.Emails) != 1 || list.Emails[0].Content != "你好" {
		t.Fatalf("list = %+v, want content 你好", list.Emails)
	}
	detail := getDetail(t, server, list.Emails[0].ID)
	if detail.Body != "你好" || detail.Subject != "gbk transport" {
		t.Fatalf("detail body=%q subject=%q, want 你好/gbk transport", detail.Body, detail.Subject)
	}
}

// TestRawTransportBackwardCompatibility 验证旧 raw_email 字段仍可用，且两者同时
// 存在时优先 raw_email_base64。
func TestRawTransportBackwardCompatibility(t *testing.T) {
	oldRaw := "Content-Type: text/plain\r\n\r\nold body"
	newRaw := "Content-Type: text/plain\r\n\r\nnew body"

	server, _ := newTestEnv(t)
	oldID := createEmail(t, server, models.EmailRequest{
		From:     "sender@example.com",
		To:       "receiver@example.com",
		RawEmail: oldRaw,
	})
	if got := getDetail(t, server, oldID).Body; got != "old body" {
		t.Errorf("legacy raw_email body = %q, want %q", got, "old body")
	}

	status, body := doRequest(t, http.MethodPost, server.URL+"/api/v1/emails", apiHeaders(), models.EmailRequest{
		From:             "sender@example.com",
		To:               "receiver@example.com",
		RawEmail:         oldRaw,
		RawEmailBase64:   base64.StdEncoding.EncodeToString([]byte(newRaw)),
		RawEmailEncoding: "base64",
	})
	if status != http.StatusCreated {
		t.Fatalf("POST status = %d, body = %s", status, body)
	}
	list := getList(t, server)
	var newestID int
	for _, email := range list.Emails {
		if email.Content == "new body" {
			newestID = email.ID
		}
	}
	if newestID == 0 {
		t.Fatalf("base64 raw did not take precedence: %+v", list.Emails)
	}
}

// TestRawBase64TransportRejectsInvalidInput 验证非法 base64 或不支持的编码标记被拒绝且不入库。
func TestRawBase64TransportRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name    string
		request models.EmailRequest
	}{
		{
			name: "invalid base64",
			request: models.EmailRequest{
				From:           "sender@example.com",
				To:             "receiver@example.com",
				RawEmailBase64: "!!!not-base64!!!",
			},
		},
		{
			name: "unsupported encoding marker",
			request: models.EmailRequest{
				From:             "sender@example.com",
				To:               "receiver@example.com",
				RawEmailBase64:   base64.StdEncoding.EncodeToString([]byte("Content-Type: text/plain\r\n\r\nhello")),
				RawEmailEncoding: "gzip",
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
			list, err := db.GetEmails(1, 10)
			if err != nil {
				t.Fatal(err)
			}
			if list.Total != 0 {
				t.Errorf("rejected transport was stored: total = %d", list.Total)
			}
		})
	}
}
