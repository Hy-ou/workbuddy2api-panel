// 上游非 2xx 响应体的日志渲染：压成单行、剥掉 HTML 标签。
package upstream

import (
	"fmt"
	"strings"
)

// httpErrSnippet 把上游非 2xx 响应体渲染成一行可读片段，供错误消息/日志直接拼接。
//
// 为什么需要单独一层：模型目录探测的两个端点（/v3/config 与企业端点家族）在
// 路由缺失/网关故障时返回的不是业务 JSON，而是**网关 HTML 错误页**。实测
// （2026-11-22，global 域）`/console/enterprises/personal/models` 返回
//
//	<html><head><title>500 Internal Server Error</title></head><body>
//	<center><h1>500 Internal Server Error</h1></center><hr><center>openresty</center>
//	<p><em>Powered by <a href="https://apisix.apache.org/">APISIX</a>.</em></p></body></html>
//
// 按 120 字节裸截断时标签占满预算、换行把一条日志撑成多行，真正有用的
// 「哪个网关、什么状态」全被切掉（线上日志就是 `<center><h1>500 Internal Server
// Error</h1></cente` 这种半截标签）。这里统一收敛：
//
//   - 折叠连续空白为单空格（日志恒单行）；
//   - 首字符是 '<'（HTML/XML 错误页）→ 只留 <title> 文本 + 网关指纹 + 原始体积，
//     形如 `html page "500 Internal Server Error" (gateway=openresty/apisix, 249B)`；
//   - 其余（JSON / 纯文本）按 n 字节截断，切点回退到 UTF-8 边界（复用
//     logfmt.Truncate 口径，避免中文 body 出半截乱码）。
func httpErrSnippet(raw []byte, n int) string {
	body := collapseSpace(string(raw))
	if body == "" {
		return "(empty body)"
	}
	if body[0] == '<' {
		return htmlPageSnippet(body)
	}
	return truncate(body, n)
}

// collapseSpace 折叠所有空白（含换行/制表/连续空格）为单空格并去首尾空白。
func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// htmlGatewayMarkers 网关错误页的产品指纹：命中即写进片段，一眼看出这是
// 「网关 5xx」而非业务侧的 JSON 错误。
var htmlGatewayMarkers = []string{
	"openresty", "apisix", "nginx", "cloudflare", "envoy", "kong", "gunicorn",
}

// htmlPageSnippet 从 HTML 错误页提取 <title> 与网关指纹，绝不回传标签原文。
// 输入为已折叠空白的单行 HTML 串。
func htmlPageSnippet(body string) string {
	lower := strings.ToLower(body)
	label := "html page"
	if i := strings.Index(lower, "<title>"); i >= 0 {
		rest := body[i+len("<title>"):]
		if j := strings.Index(strings.ToLower(rest), "</title>"); j >= 0 {
			if title := collapseSpace(rest[:j]); title != "" {
				label = fmt.Sprintf("html page %q", truncate(title, 80))
			}
		}
	}
	var hit []string
	for _, m := range htmlGatewayMarkers {
		if strings.Contains(lower, m) {
			hit = append(hit, m)
		}
	}
	if len(hit) == 0 {
		return fmt.Sprintf("%s (%dB)", label, len(body))
	}
	return fmt.Sprintf("%s (gateway=%s, %dB)", label, strings.Join(hit, "/"), len(body))
}
