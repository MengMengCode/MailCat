package handlers_test

import (
	"encoding/json"
	"net/http"
	"testing"
)

// TestAPIAuthOnlyAcceptsAuthorizationHeader 验证 URL query 中的 token 已失效，
// 只有 Authorization: Bearer 请求头可以访问邮件 API；管理员会话流程不受影响。
func TestAPIAuthOnlyAcceptsAuthorizationHeader(t *testing.T) {
	server, _ := newTestEnv(t)
	createEmail(t, server, defaultRequest("Content-Type: text/plain\r\n\r\nbody"))

	tests := []struct {
		name    string
		url     string
		headers map[string]string
		want    int
	}{
		{
			name:    "correct header",
			url:     "/api/v1/emails",
			headers: apiHeaders(),
			want:    http.StatusOK,
		},
		{
			name:    "missing header",
			url:     "/api/v1/emails",
			headers: map[string]string{"Content-Type": "application/json"},
			want:    http.StatusUnauthorized,
		},
		{
			name:    "wrong header",
			url:     "/api/v1/emails",
			headers: map[string]string{"Authorization": "Bearer wrong-token"},
			want:    http.StatusUnauthorized,
		},
		{
			name:    "query token only",
			url:     "/api/v1/emails?token=" + testAPIToken,
			headers: map[string]string{"Content-Type": "application/json"},
			want:    http.StatusUnauthorized,
		},
		{
			name:    "query and correct header",
			url:     "/api/v1/emails?token=" + testAPIToken,
			headers: apiHeaders(),
			want:    http.StatusOK,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			status, body := doRequest(t, http.MethodGet, server.URL+test.url, test.headers, nil)
			if status != test.want {
				t.Fatalf("GET %s status = %d, want %d, body = %s", test.url, status, test.want, body)
			}
			if status == http.StatusUnauthorized {
				var response map[string]string
				if err := json.Unmarshal(body, &response); err != nil || response["error"] != "Unauthorized" {
					t.Errorf("401 body = %s, want error Unauthorized", body)
				}
			}
		})
	}

	// 写接口同样只接受请求头。
	status, body := doRequest(t, http.MethodPost, server.URL+"/api/v1/emails?token="+testAPIToken,
		map[string]string{"Content-Type": "application/json"}, defaultRequest("Content-Type: text/plain\r\n\r\nquery token"))
	if status != http.StatusUnauthorized {
		t.Fatalf("POST with query token status = %d, want %d, body = %s", status, http.StatusUnauthorized, body)
	}
}

func TestAdminSessionStillWorks(t *testing.T) {
	server, _ := newTestEnv(t)
	createEmail(t, server, defaultRequest("Content-Type: text/plain\r\n\r\nbody"))

	status, body := doRequest(t, http.MethodGet, server.URL+"/admin/api/emails", loginAdmin(t, server), nil)
	if status != http.StatusOK {
		t.Fatalf("GET /admin/api/emails status = %d, body = %s", status, body)
	}
}
