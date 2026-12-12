package utils

import (
	"encoding/base64"
	"testing"
)

func TestDecodeTransferEncodingBase64Whitespace(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte("hello"))
	folded := encoded[:4] + "\r\n " + encoded[4:] + "\t"

	got, err := DecodeTransferEncoding(folded, "base64")
	if err != nil {
		t.Fatalf("decode folded base64: %v", err)
	}
	if got != "hello" {
		t.Fatalf("decoded = %q, want %q", got, "hello")
	}

	// Go 的 StdEncoding 只忽略 CR/LF，不忽略空格和 TAB；过滤是为了 MIME 折叠空白。
	if _, err := base64.StdEncoding.DecodeString(encoded[:4] + " " + encoded[4:]); err == nil {
		t.Error("base64.StdEncoding accepted a space, expected an error")
	}
	if _, err := base64.StdEncoding.DecodeString(encoded[:4] + "\r\n" + encoded[4:]); err != nil {
		t.Errorf("base64.StdEncoding rejected CRLF, expected it to be ignored: %v", err)
	}
}

func TestDecodeTransferEncodingFailures(t *testing.T) {
	if _, err := DecodeTransferEncoding("!!!not-base64!!!", "base64"); err == nil {
		t.Error("invalid base64 decoded without error")
	}
	if _, err := DecodeTransferEncoding("hello", "x-uuencode"); err == nil {
		t.Error("unknown encoding decoded without error")
	}
}

func TestDecodeTransferEncodingIdentity(t *testing.T) {
	for _, encoding := range []string{"7bit", "8bit", "binary", ""} {
		got, err := DecodeTransferEncoding("plain text", encoding)
		if err != nil {
			t.Errorf("encoding %q returned error: %v", encoding, err)
		}
		if got != "plain text" {
			t.Errorf("encoding %q decoded to %q, want unchanged", encoding, got)
		}
	}
}
