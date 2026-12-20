package router_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mailcat/internal/database"
	"mailcat/internal/router"
)

const (
	limitTestToken    = "limit-test-token"
	limitTestPassword = "limit-test-password"
	requestBodyLimit  = 10 << 20
)

func newLimitTestServer(t *testing.T) (*httptest.Server, *database.DB) {
	t.Helper()

	db, err := database.NewDB(filepath.Join(t.TempDir(), "mailcat-limit.db"))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	server := httptest.NewServer(router.SetupRouter(db, limitTestToken, limitTestPassword))
	t.Cleanup(server.Close)
	return server, db
}

func sendRequest(t *testing.T, client *http.Client, method, url string, body []byte, chunked bool, headers map[string]string) (int, []byte) {
	t.Helper()

	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if chunked {
		// ContentLength 为 -1 时 net/http 使用真实 chunked 传输，不发送 Content-Length。
		req.ContentLength = -1
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return resp.StatusCode, data
}

func emailJSON(t *testing.T, size int) []byte {
	t.Helper()

	prefix := `{"from":"a@example.com","to":"b@example.com","subject":"limit","body":"`
	suffix := `"}`
	padding := size - len(prefix) - len(suffix)
	if padding < 0 {
		t.Fatalf("size %d is too small for the JSON envelope", size)
	}
	return []byte(prefix + strings.Repeat("x", padding) + suffix)
}

func paddedJSON(t *testing.T, size int) []byte {
	t.Helper()

	valid := `{"from":"a@example.com","to":"b@example.com","subject":"pad","body":"ok"}`
	if size <= len(valid) {
		t.Fatalf("size %d is too small for the padded JSON", size)
	}
	return []byte(valid + strings.Repeat(" ", size-len(valid)))
}

func preview(body []byte) string {
	const max = 200
	if len(body) <= max {
		return string(body)
	}
	return string(body[:max]) + "..."
}

func emailTotal(t *testing.T, db *database.DB) int {
	t.Helper()

	list, err := db.GetEmails(1, 1)
	if err != nil {
		t.Fatalf("count emails: %v", err)
	}
	return list.Total
}

// TestRequestBodyLimitEmail 验证固定长度与未知长度（真实 chunked）请求都执行
// 10MiB 上限，且超限时在任何入库副作用之前返回 413。
func TestRequestBodyLimitEmail(t *testing.T) {
	server, db := newLimitTestServer(t)
	client := &http.Client{Timeout: 60 * time.Second}
	headers := map[string]string{
		"Content-Type":  "application/json",
		"Authorization": "Bearer " + limitTestToken,
	}

	tests := []struct {
		name       string
		body       []byte
		chunked    bool
		wantStatus int
	}{
		{"small_fixed", emailJSON(t, 1024), false, http.StatusCreated},
		{"small_chunked", emailJSON(t, 1024), true, http.StatusCreated},
		{"exact_limit_fixed", emailJSON(t, requestBodyLimit), false, http.StatusCreated},
		{"exact_limit_chunked", emailJSON(t, requestBodyLimit), true, http.StatusCreated},
		{"one_over_limit_fixed", emailJSON(t, requestBodyLimit+1), false, http.StatusRequestEntityTooLarge},
		{"one_over_limit_chunked", emailJSON(t, requestBodyLimit+1), true, http.StatusRequestEntityTooLarge},
		{"eleven_mib_chunked", emailJSON(t, 11<<20), true, http.StatusRequestEntityTooLarge},
		{"trailing_whitespace_over_limit_fixed", paddedJSON(t, requestBodyLimit+1), false, http.StatusRequestEntityTooLarge},
		{"trailing_whitespace_over_limit_chunked", paddedJSON(t, requestBodyLimit+1), true, http.StatusRequestEntityTooLarge},
		{"malformed_json", []byte(`{"broken":`), false, http.StatusBadRequest},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			before := emailTotal(t, db)
			status, body := sendRequest(t, client, http.MethodPost, server.URL+"/api/v1/emails", test.body, test.chunked, headers)
			if status != test.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", status, test.wantStatus, preview(body))
			}
			after := emailTotal(t, db)
			wantDelta := 0
			if test.wantStatus == http.StatusCreated {
				wantDelta = 1
			}
			if after-before != wantDelta {
				t.Fatalf("stored emails changed by %d, want %d", after-before, wantDelta)
			}
		})
	}
}

// TestRequestBodyLimitAdmin 验证管理员 JSON 消费路径同样受限，超限时不会进入
// 配置保存 handler；正常登录与配置保存行为保持不变。
func TestRequestBodyLimitAdmin(t *testing.T) {
	server, _ := newLimitTestServer(t)
	client := &http.Client{Timeout: 60 * time.Second}

	passwordHash := sha256.Sum256([]byte(limitTestPassword))
	loginBody, err := json.Marshal(map[string]string{"password": hex.EncodeToString(passwordHash[:])})
	if err != nil {
		t.Fatalf("marshal login body: %v", err)
	}

	status, body := sendRequest(t, client, http.MethodPost, server.URL+"/admin/login", loginBody, false, map[string]string{"Content-Type": "application/json"})
	if status != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", status, body)
	}
	var loginResponse struct {
		Session string `json:"session"`
	}
	if err := json.Unmarshal(body, &loginResponse); err != nil || loginResponse.Session == "" {
		t.Fatalf("decode login response: %v (body=%s)", err, body)
	}
	adminHeaders := map[string]string{
		"Content-Type":    "application/json",
		"X-Admin-Session": loginResponse.Session,
	}

	validConfig := []byte(`{"api_token":"new-token","admin_password":"new-password"}`)
	status, body = sendRequest(t, client, http.MethodPost, server.URL+"/admin/api/config", validConfig, false, adminHeaders)
	if status != http.StatusOK {
		t.Fatalf("normal config status = %d, body = %s", status, body)
	}

	overLimit := emailJSON(t, requestBodyLimit+1)
	status, body = sendRequest(t, client, http.MethodPost, server.URL+"/admin/api/config", overLimit, true, adminHeaders)
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized config status = %d, want %d (body=%s)", status, http.StatusRequestEntityTooLarge, preview(body))
	}
	if strings.Contains(string(body), "Configuration saved") {
		t.Fatalf("oversized config reached SaveConfig: %s", body)
	}

	// 登录请求同样先经过统一上限；超限登录被 413 拒绝，之后的正常登录仍可用。
	status, body = sendRequest(t, client, http.MethodPost, server.URL+"/admin/login", emailJSON(t, requestBodyLimit+1), true, map[string]string{"Content-Type": "application/json"})
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized login status = %d, want %d (body=%s)", status, http.StatusRequestEntityTooLarge, preview(body))
	}
	status, body = sendRequest(t, client, http.MethodPost, server.URL+"/admin/login", loginBody, false, map[string]string{"Content-Type": "application/json"})
	if status != http.StatusOK {
		t.Fatalf("login after rejected oversized request status = %d, body = %s", status, body)
	}
}
