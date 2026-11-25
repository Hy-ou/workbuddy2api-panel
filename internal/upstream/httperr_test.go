package upstream

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// apisix500Page 线上实测的网关 500 页原文（2026-11-22，global 域
// /console/enterprises/personal/models）。带换行/缩进，正是旧实现把日志
// 撑成多行、且 120B 截断后只剩半截标签的样本。
const apisix500Page = `<html>
 <head><title>500 Internal Server Error</title></head>
 <body>
 <center><h1>500 Internal Server Error</h1></center>
 <hr><center>openresty</center>
 <p><em>Powered by <a href="https://apisix.apache.org/">APISIX</a>.</em></p>
</body>
</html>`

func TestHTTPErrSnippetHTMLGatewayPage(t *testing.T) {
	got := httpErrSnippet([]byte(apisix500Page), 120)
	if strings.ContainsAny(got, "<>") {
		t.Errorf("HTML page leaked tags: %q", got)
	}
	if strings.ContainsAny(got, "\r\n\t") {
		t.Errorf("snippet must stay single-line: %q", got)
	}
	if !strings.Contains(got, "500 Internal Server Error") {
		t.Errorf("snippet lost the status title: %q", got)
	}
	for _, gw := range []string{"openresty", "apisix"} {
		if !strings.Contains(got, gw) {
			t.Errorf("snippet lost gateway fingerprint %q: %q", gw, got)
		}
	}
	if !strings.Contains(got, "B)") {
		t.Errorf("snippet should keep the raw body size: %q", got)
	}
}

func TestHTTPErrSnippetHTMLWithoutTitle(t *testing.T) {
	got := httpErrSnippet([]byte("<html><body><h1>boom</h1></body></html>"), 120)
	if strings.ContainsAny(got, "<>") {
		t.Errorf("HTML page leaked tags: %q", got)
	}
	if !strings.Contains(got, "html page") {
		t.Errorf("snippet = %q, want html page label", got)
	}
}

func TestHTTPErrSnippetJSONTruncated(t *testing.T) {
	body := `{"code":14003,"msg":"too many requests","requestId":"4c7d0366b9718f16cf86b114c65db718"}`
	got := httpErrSnippet([]byte(body), 40)
	if len(got) > 40 {
		t.Errorf("snippet len=%d > 40: %q", len(got), got)
	}
	if !strings.HasPrefix(body, got) {
		t.Errorf("snippet %q is not a prefix of the JSON body", got)
	}
	if !strings.Contains(got, "14003") {
		t.Errorf("snippet lost the business code: %q", got)
	}
}

func TestHTTPErrSnippetMultibyteSafe(t *testing.T) {
	body := `{"msg":"模型繁忙，请换模型或稍后重试"}`
	got := httpErrSnippet([]byte(body), 20)
	if !utf8.ValidString(got) {
		t.Fatalf("snippet cut inside a rune: %q", got)
	}
	if !strings.HasPrefix(body, got) {
		t.Errorf("snippet %q is not a prefix of the body", got)
	}
}

func TestHTTPErrSnippetEmptyBody(t *testing.T) {
	if got := httpErrSnippet(nil, 120); got != "(empty body)" {
		t.Errorf("empty body snippet = %q", got)
	}
	if got := httpErrSnippet([]byte("   \n\t "), 120); got != "(empty body)" {
		t.Errorf("blank body snippet = %q", got)
	}
}

func TestHTTPErrSnippetCollapsesWhitespace(t *testing.T) {
	got := httpErrSnippet([]byte("line1\n\n  line2\tline3"), 120)
	if got != "line1 line2 line3" {
		t.Errorf("snippet = %q", got)
	}
}
