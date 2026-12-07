package webfetch

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"wen/internal/plugin"
)

func newTool(t *testing.T, cfg map[string]any) plugin.Tool {
	t.Helper()
	p := New()
	// httptest 的地址就是 127.0.0.1，而生产路径一律不许抓本机；地址检查本身由
	// TestRejectPrivateAddress 单独盯。
	p.allowLocal = true
	if err := p.Init(plugin.InitContext{}, cfg); err != nil {
		t.Fatal(err)
	}
	return p.Tools()[0]
}

func fetch(t *testing.T, tool plugin.Tool, url string) (string, error) {
	t.Helper()
	args, _ := json.Marshal(map[string]string{"url": url})
	return tool.Execute(context.Background(), args)
}

func TestFetchStripsHTML(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><body><h1>你好</h1><p>第一段内容</p>
<script>var x = "不应出现";</script></body></html>`)
	}))
	defer srv.Close()

	out, err := fetch(t, newTool(t, nil), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	// 剥标签本身的细节由 internal/plugin 的 TestStripHTML 盯；这里只确认它确实被接上了
	for _, want := range []string{"[HTTP 200]", "你好", "第一段内容"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	for _, ban := range []string{"<script", "不应出现", "<p>"} {
		if strings.Contains(out, ban) {
			t.Errorf("should not contain %q in:\n%s", ban, out)
		}
	}
}

func TestTruncate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, strings.Repeat("a", 5000))
	}))
	defer srv.Close()

	out, err := fetch(t, newTool(t, map[string]any{"max_bytes": 1000}), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "已截断") {
		t.Errorf("expected truncation note, got %d bytes", len(out))
	}
}

func TestRejectPrivateAddress(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
	}))
	defer srv.Close()

	// 不置 allowLocal：这就是生产路径上的那份配置
	p := New()
	if err := p.Init(plugin.InitContext{}, nil); err != nil {
		t.Fatal(err)
	}
	tool := p.Tools()[0]

	for _, u := range []string{
		srv.URL,                  // 127.0.0.1
		"http://localhost:8080/", // 名字指向本机
		"http://169.254.169.254/latest/meta-data/", // 云厂商元数据
		"http://[::1]:8080/",                       // IPv6 回环
		"http://10.0.0.1/admin",                    // 私网
	} {
		if _, err := fetch(t, tool, u); err == nil {
			t.Errorf("%s should have been refused", u)
		} else {
			if !strings.Contains(err.Error(), "公网") {
				t.Errorf("%s: expected the public-only message, got %v", u, err)
			}
			if plugin.IsRetryable(err) {
				t.Errorf("%s: a blocked address must not be retryable", u)
			}
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("a refused address must not reach the server, got %d requests", n)
	}
}

// 只读请求的瞬时连接失败可以原地址重试。
func TestTransientNetworkErrorIsRetryable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()

	_, err := fetch(t, newTool(t, nil), url)
	if err == nil || !plugin.IsRetryable(err) {
		t.Fatalf("连接失败应标记为可重试，实际 err=%v", err)
	}
}

// Go 的传输层会把提前关闭的连接转成这个独立错误，也必须算可重试。
func TestRetryableServerClosedIdle(t *testing.T) {
	err := fmt.Errorf("Get %q: %w", "http://example.invalid/", errors.New("http: server closed idle connection"))
	if !retryableNetworkErr(err) {
		t.Fatalf("server closed idle connection 应可重试：%v", err)
	}
}

// 响应头之前断开连接时，第一次失败应可重试；第二次连上就应成功。
func TestHeadersClosedBeforeResponseIsRetryable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var first atomic.Bool
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			// 先读完请求头，避免服务端在客户端还在写请求时就发响应/关连接，
			// 否则会出现 unsolicited response 或连接被重置，断线时机不稳定。
			br := bufio.NewReader(conn)
			for {
				line, err := br.ReadString('\n')
				if err != nil || line == "\r\n" {
					break
				}
			}
			if first.CompareAndSwap(false, true) {
				_ = conn.Close() // 第一次：响应头之前断开
				continue
			}
			_, _ = io.WriteString(conn,
				"HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nhi")
			_ = conn.Close()
		}
	}()

	tool := newTool(t, map[string]any{"timeout_seconds": 2})
	url := "http://" + ln.Addr().String()
	if _, err := fetch(t, tool, url); err == nil || !plugin.IsRetryable(err) {
		t.Fatalf("响应头前断开应标记为可重试，实际 err=%v", err)
	}
	out, err := fetch(t, tool, url)
	if err != nil {
		t.Fatalf("第二次请求应成功，实际 err=%v", err)
	}
	if !strings.Contains(out, "hi") {
		t.Errorf("第二次请求内容不对：%q", out)
	}
}

// 重定向循环不是瞬时故障：重试同一个地址还会循环，不能放行。
func TestRedirectLoopIsNotRetryable(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL, http.StatusFound)
	}))
	defer srv.Close()

	_, err := fetch(t, newTool(t, nil), srv.URL)
	if err == nil || plugin.IsRetryable(err) || !strings.Contains(err.Error(), "重定向") {
		t.Fatalf("重定向循环应返回不可重试的错误，实际 err=%v", err)
	}
}

func TestRedirectCallback(t *testing.T) {
	p := New()
	if err := p.Init(plugin.InitContext{}, nil); err != nil {
		t.Fatal(err)
	}
	cb := p.client.CheckRedirect
	if cb == nil {
		t.Fatal("the client has no redirect callback")
	}

	public, _ := http.NewRequest(http.MethodGet, "https://example.com/", nil)
	if err := cb(public, nil); err != nil {
		t.Errorf("a public hop should pass: %v", err)
	}

	// 跳到元数据地址：拨号那一层在没有代理时也能拦，但走代理时只有这里拦得住，
	// 所以这条分支不能只是摆设。
	private, _ := http.NewRequest(http.MethodGet, "http://169.254.169.254/latest/meta-data/", nil)
	if err := cb(private, nil); !errors.Is(err, plugin.ErrBlockedAddr) {
		t.Errorf("a hop to a metadata address should be refused, got %v", err)
	}

	loop, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:8080/", nil)
	if err := cb(loop, nil); !errors.Is(err, plugin.ErrBlockedAddr) {
		t.Errorf("a hop to loopback should be refused, got %v", err)
	}

	// 设了回调之后十跳上限由我们自己维持
	via := make([]*http.Request, 10)
	if err := cb(public, via); err == nil {
		t.Error("the eleventh hop should be refused")
	}
}

func TestRejectNonHTTP(t *testing.T) {
	tool := newTool(t, nil)
	for _, u := range []string{"file:///etc/passwd", "ftp://x", "not-a-url"} {
		if _, err := fetch(t, tool, u); err == nil {
			t.Errorf("url %q should be rejected", u)
		}
	}
}
