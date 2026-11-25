package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/pool"
	"github.com/linguo2625469/workbuddy2api-panel/internal/scheduler"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

// stubScheduler 返回一个把上游全部指向本地桩的 scheduler：只统计 daily-checkin 次数，
// 余额固定回 500/1000，其余端点 404（连登管家那一路失败不影响本用例断言）。
func stubScheduler(t *testing.T, checkins *atomic.Int32) *scheduler.Scheduler {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/daily-checkin"):
			checkins.Add(1)
			w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
		case strings.HasSuffix(r.URL.Path, "/get-user-resource"):
			w.Write([]byte(`{"code":0,"data":{"Response":{"Data":{"Accounts":[` +
				`{"CycleCapacitySize":1000,"CycleCapacityRemain":500,"CycleCapacityUsed":0}]}}}}`))
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	p := pool.New("")
	p.Add(&auth.Auth{UID: "u1", AccessToken: "at", RefreshToken: "rt", ExpiresAt: 9999999999})
	return scheduler.New(scheduler.Config{
		Pool:     p,
		Upstream: &upstream.Client{HTTP: srv.Client(), ChatBaseCN: srv.URL, BillingBaseCN: srv.URL},
	})
}

func withDelay(t *testing.T, d time.Duration) {
	t.Helper()
	prev := startupCheckinDelay
	startupCheckinDelay = d
	t.Cleanup(func() { startupCheckinDelay = prev })
}

// TestStartupCheckinFiresOnce 启动补签到：宽限睡满后对池内账号打一次签到。
func TestStartupCheckinFiresOnce(t *testing.T) {
	var checkins atomic.Int32
	sch := stubScheduler(t, &checkins)
	withDelay(t, 10*time.Millisecond)

	startupCheckin(context.Background(), sch)

	if got := checkins.Load(); got != 1 {
		t.Errorf("daily-checkin calls=%d want 1", got)
	}
}

// TestStartupCheckinSkippedOnShutdown 宽限期内收到退出信号：不打卡（下一次启动照旧补跑）。
func TestStartupCheckinSkippedOnShutdown(t *testing.T) {
	var checkins atomic.Int32
	sch := stubScheduler(t, &checkins)
	withDelay(t, time.Hour)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	startupCheckin(ctx, sch)

	if got := checkins.Load(); got != 0 {
		t.Errorf("daily-checkin calls=%d want 0", got)
	}
}
