package base

import (
	"bufio"
	"strings"
	"testing"
)

// readChunked —— 分块传输解码(含扩展参数、零块结束)。
func TestReadChunked(t *testing.T) {
	body := "4\r\nWiki\r\n6\r\npedia \r\nE\r\nin \r\n\r\nchunks.\r\n0\r\n\r\n"
	got, err := readChunked(bufio.NewReader(strings.NewReader(body)))
	if err != nil {
		t.Fatalf("readChunked: %v", err)
	}
	if want := "Wikipedia in \r\n\r\nchunks."; string(got) != want {
		t.Fatalf("body = %q, want %q", got, want)
	}
}

// proxyHost —— 优先 HTTPS_PROXY,补默认端口;没设置则空串(直连)。
// 注意:Windows 上环境变量名大小写不敏感,https_proxy 与 HTTPS_PROXY 是同一个变量。
func TestProxyHost(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:8888")
	if got := proxyHost(); got != "127.0.0.1:8888" {
		t.Fatalf("proxyHost = %q, want 127.0.0.1:8888", got)
	}
	t.Setenv("HTTPS_PROXY", "http://proxy.example.com")
	if got := proxyHost(); got != "proxy.example.com:443" {
		t.Fatalf("proxyHost = %q, want proxy.example.com:443", got)
	}
	t.Setenv("HTTPS_PROXY", "")
	if got := proxyHost(); got != "" {
		t.Fatalf("proxyHost = %q, want empty", got)
	}
}
