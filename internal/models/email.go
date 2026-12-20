package models

import (
	"time"
)

type Email struct {
	ID         int       `json:"id" db:"id"`
	From       string    `json:"from" db:"from_address"`
	To         string    `json:"to" db:"to_address"`
	Subject    string    `json:"subject" db:"subject"`
	Body       string    `json:"body" db:"body"`
	HTMLBody   string    `json:"html_body" db:"html_body"`
	Headers    string    `json:"headers" db:"headers"`
	RawEmail   string    `json:"raw_email" db:"raw_email"`
	ReceivedAt time.Time `json:"received_at" db:"received_at"`
	CreatedAt  time.Time `json:"created_at" db:"created_at"`
}

type EmailRequest struct {
	From     string            `json:"from" binding:"required"`
	To       string            `json:"to" binding:"required"`
	Subject  string            `json:"subject"`
	Body     string            `json:"body"`
	HTMLBody string            `json:"html_body"`
	Headers  map[string]string `json:"headers"`
	// RawEmail 是旧的原始报文传输字段，保留以兼容旧客户端/旧 Worker。
	RawEmail string `json:"raw_email"`
	// RawEmailBase64 是原始报文的 base64 编码，用于无损传输 8bit 非 UTF-8 字节。
	// 与 RawEmail 同时存在时以本字段为准；新 Worker 只上传本字段。
	RawEmailBase64   string `json:"raw_email_base64"`
	RawEmailEncoding string `json:"raw_email_encoding"`
}

type EmailListResponse struct {
	Emails []Email `json:"emails"`
	Total  int     `json:"total"`
	Page   int     `json:"page"`
	Limit  int     `json:"limit"`
}
