package upstream

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
)

// globalV3Catalog /v3/config 正常形态（两模型即可判并集/回落）。
const globalV3Catalog = `{"code":0,"data":{"models":[
	{"id":"gpt-6-sol","maxInputTokens":1000000,"maxOutputTokens":128000,"supportsReasoning":true,"reasoning":{"defaultEffort":"high","supportedEfforts":["low","high"]}},
	{"id":"grok-4.7","maxInputTokens":256000,"maxOutputTokens":64000}
]}}`

// deadEnterpriseServer 复刻 2026-11-22 线上 global 域形态：
//   - /v3/config 正常（模型目录唯一来源）；
//   - /v2/enterprises/personal/models → 404 路由缺失；
//   - /console/enterprises/personal/models → 500 网关 HTML 页（APISIX/openresty）。
type deadEnterpriseServer struct {
	srv     *httptest.Server
	v3Hits  atomic.Int32
	entHits atomic.Int32
	v3Fail  atomic.Bool
}

func newDeadEnterpriseServer(t *testing.T) *deadEnterpriseServer {
	t.Helper()
	d := &deadEnterpriseServer{}
	d.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v3/config":
			d.v3Hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if d.v3Fail.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				io.WriteString(w, `{"code":500,"msg":"config down"}`)
				return
			}
			io.WriteString(w, globalV3Catalog)
		case "/v2/enterprises/personal/models":
			d.entHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"error_msg":"404 Route Not Found"}`)
		case "/console/enterprises/personal/models":
			d.entHits.Add(1)
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusInternalServerError)
			io.WriteString(w, apisix500Page)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(d.srv.Close)
	return d
}

// client 构造指向假上游的 global 路由客户端与账号。
func (d *deadEnterpriseServer) client(t *testing.T) (*Client, *auth.Auth) {
	t.Helper()
	c := New()
	c.ChatBaseGlobal = d.srv.URL
	a := &auth.Auth{AccessToken: "at", UID: "u1", Domain: "www.workbuddy.ai"}
	if got := a.Realm(); got != "global" {
		t.Fatalf("test account realm=%q want global", got)
	}
	return c, a
}

// resetGlobalCatalogCache 模拟成功缓存 TTL 到期（下一轮目录刷新）。
func resetGlobalCatalogCache(c *Client) {
	c.globalModels.Lock()
	c.globalModels.fetched = time.Time{}
	c.globalModels.lastFail = time.Time{}
	c.globalModels.Unlock()
}

// TestGlobalModelsQuietlyIgnoresDeadEnterpriseFamily 回归 2026-11-22 线上日志：
// global 企业端点家族整体失效（404 + 网关 500 HTML）时，目录仍应由 /v3/config
// 完整产出；失败只记一行无级别提示，且 30min 抑制期内不再重打上游/刷日志。
func TestGlobalModelsQuietlyIgnoresDeadEnterpriseFamily(t *testing.T) {
	d := newDeadEnterpriseServer(t)
	c, a := d.client(t)

	var buf bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(orig)

	names := c.FetchGlobalModels(a)
	if len(names) != 2 || names[0] != "gpt-6-sol" || names[1] != "grok-4.7" {
		t.Fatalf("names=%v want [gpt-6-sol grok-4.7]", names)
	}
	if got := d.v3Hits.Load(); got < 3 {
		t.Errorf("v3/config hits=%d want 3 UA routes", got)
	}
	if got := d.entHits.Load(); got != 2 {
		t.Fatalf("first probe enterprise hits=%d want 2 (v2 404 -> console 500)", got)
	}

	logs := buf.String()
	if strings.Contains(logs, "<") {
		t.Errorf("HTML error page leaked into log output:\n%s", logs)
	}
	if strings.Contains(logs, "WARN: [upstream] global models: enterprise") {
		t.Errorf("enterprise-only failure must not be a WARN:\n%s", logs)
	}
	if n := strings.Count(logs, "enterprise supplement unavailable"); n != 1 {
		t.Errorf("want exactly one ignored-notice, got %d:\n%s", n, logs)
	}
	if !c.enterpriseProbeBlocked() {
		t.Fatal("enterprise family should be suppressed after failure")
	}

	// 下一轮刷新：抑制期内不得再打企业端点，也不得再刷日志。
	resetGlobalCatalogCache(c)
	buf.Reset()
	before := d.entHits.Load()
	if names := c.FetchGlobalModels(a); len(names) != 2 {
		t.Fatalf("second probe names=%v", names)
	}
	if got := d.entHits.Load(); got != before {
		t.Errorf("suppressed probe hit the dead family again: %d -> %d", before, got)
	}
	if out := strings.TrimSpace(buf.String()); out != "" {
		t.Errorf("suppressed probe should stay silent, got:\n%s", out)
	}
}

// TestGlobalModelsForcesEnterpriseReprobeWhenV3Fails 抑制只作用于「补充路」：
// /v3/config 全失败时必须无视抑制强制重探企业端点（否则降级路径被抑制空转），
// 且两路全失败只留一条总览 WARN、不含 HTML。
func TestGlobalModelsForcesEnterpriseReprobeWhenV3Fails(t *testing.T) {
	d := newDeadEnterpriseServer(t)
	c, a := d.client(t)

	var buf bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(orig)

	if names := c.FetchGlobalModels(a); len(names) == 0 {
		t.Fatalf("warm-up probe got no models")
	}
	if !c.enterpriseProbeBlocked() {
		t.Fatal("expected enterprise family suppressed after warm-up")
	}

	d.v3Fail.Store(true)
	resetGlobalCatalogCache(c)
	buf.Reset()
	before := d.entHits.Load()

	if names := c.FetchGlobalModels(a); names != nil {
		t.Fatalf("both routes dead: names=%v want nil", names)
	}
	if got := d.entHits.Load(); got <= before {
		t.Errorf("forced re-probe did not hit enterprise: %d -> %d", before, got)
	}
	logs := buf.String()
	if strings.Contains(logs, "<") {
		t.Errorf("HTML error page leaked into log output:\n%s", logs)
	}
	if !strings.Contains(logs, "all probes failed") {
		t.Errorf("missing total-failure WARN:\n%s", logs)
	}
}
