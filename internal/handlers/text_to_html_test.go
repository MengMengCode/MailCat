package handlers

import (
	"strings"
	"testing"
)

const textToHTMLWrapper = `<div style="font-family: monospace; white-space: pre-wrap; word-wrap: break-word;">`

func wrappedTextToHTML(inner string) string {
	return textToHTMLWrapper + inner + `</div>`
}

func TestTextToHTMLEscapesTags(t *testing.T) {
	input := `<b>bold</b> & <img src="x" onerror='alert(1)'>`
	want := wrappedTextToHTML(
		`&lt;b&gt;bold&lt;/b&gt; &amp; &lt;img src=&quot;x&quot; onerror=&#39;alert(1)&#39;&gt;`,
	)

	if got := textToHTML(input); got != want {
		t.Fatalf("textToHTML() = %q, want %q", got, want)
	}
	if strings.Contains(textToHTML(input), "<b>") || strings.Contains(textToHTML(input), "<img") {
		t.Fatal("textToHTML must not emit injected tags")
	}
}

func TestTextToHTMLLinkAttributes(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		want        string
		wantAnchors int
	}{
		{
			name:  "url ampersand escaped once in href and text",
			input: `https://x/?a=1&b=2`,
			want: wrappedTextToHTML(
				`<a href="https://x/?a=1&amp;b=2" target="_blank" rel="noopener noreferrer">https://x/?a=1&amp;b=2</a>`,
			),
			wantAnchors: 1,
		},
		{
			name:  "email becomes mailto link",
			input: `mail me@example.com now`,
			want: wrappedTextToHTML(
				`mail <a href="mailto:me@example.com">me@example.com</a> now`,
			),
			wantAnchors: 1,
		},
		{
			name:  "url containing email is a single url link",
			input: `https://example.com/u@example.com?x=1`,
			want: wrappedTextToHTML(
				`<a href="https://example.com/u@example.com?x=1" target="_blank" rel="noopener noreferrer">https://example.com/u@example.com?x=1</a>`,
			),
			wantAnchors: 1,
		},
		{
			name:  "trailing punctuation stays outside href",
			input: `See https://example.com/a., and (https://example.com/b).`,
			want: wrappedTextToHTML(
				`See <a href="https://example.com/a" target="_blank" rel="noopener noreferrer">https://example.com/a</a>., and (` +
					`<a href="https://example.com/b" target="_blank" rel="noopener noreferrer">https://example.com/b</a>).`,
			),
			wantAnchors: 2,
		},
		{
			name:  "balanced parentheses stay in href",
			input: `https://example.com/wiki/Foo_(bar)`,
			want: wrappedTextToHTML(
				`<a href="https://example.com/wiki/Foo_(bar)" target="_blank" rel="noopener noreferrer">https://example.com/wiki/Foo_(bar)</a>`,
			),
			wantAnchors: 1,
		},
		{
			name:        "unicode newline and repeated spaces",
			input:       "你好\r\n世界  你好",
			want:        wrappedTextToHTML("你好<br>世界 &nbsp;你好"),
			wantAnchors: 0,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := textToHTML(test.input)
			if got != test.want {
				t.Fatalf("textToHTML(%q) = %q, want %q", test.input, got, test.want)
			}
			if anchors := strings.Count(got, "<a "); anchors != test.wantAnchors {
				t.Errorf("anchor count = %d, want %d: %q", anchors, test.wantAnchors, got)
			}
			if strings.Contains(got, "<a href=\"mailto:https://") {
				t.Errorf("url was wrapped as mailto: %q", got)
			}
		})
	}
}

func TestTextToHTMLNoNestedAnchors(t *testing.T) {
	got := textToHTML("https://example.com/u@example.com and me@example.com")
	if strings.Count(got, "<a ") != 2 {
		t.Fatalf("anchor count = %d, want 2: %q", strings.Count(got, "<a "), got)
	}
	if strings.Contains(got, "<a href=\"mailto:https") {
		t.Fatalf("url was wrapped as mailto: %q", got)
	}
	if strings.Contains(got, "<a href=\"https://example.com/u@example.com\" target=\"_blank\" rel=\"noopener noreferrer\">https://example.com/u@example.com</a>") == false {
		t.Fatalf("url with embedded email is not a single anchor: %q", got)
	}
}
