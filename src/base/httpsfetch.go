// httpsfetch.go —— 最小 HTTPS GET(只用 net + crypto/tls,不引入 net/http)。
//
// 为什么不用 net/http:net/http 会拖进 crypto/tls + crypto/x509 + net +
// x/net/idna + x/text 这一整套依赖树,实测让 cccc.exe 多出约 3MB(11.1MB →
// 7.7MB → 4.5MB 这一档里的大头)。cccc 只向 openrouter.ai 这一个公开接口
// 取 JSON,不需要 HTTP 客户端的完整能力,这里手写一个够用的 GET:
// 状态行 + 响应头 + body(支持 chunked / gzip / 重定向 / HTTPS_PROXY)。
package base

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// maxRedirects —— 重定向跟随上限。
const maxRedirects = 5

// HttpsGet —— 取 https URL 的 body 字节(非 200 直接报错)。
// 网络偶发抖动(TLS 握手超时之类)会重试一次,再失败才返回错误。
func HttpsGet(rawURL string, timeout time.Duration) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		body, err := httpsGetFollow(rawURL, timeout)
		if err == nil {
			return body, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// httpsGetFollow —— 单次请求 + 跟随重定向。
func httpsGetFollow(rawURL string, timeout time.Duration) ([]byte, error) {
	current := rawURL
	for i := 0; i <= maxRedirects; i++ {
		body, code, loc, err := httpsGetOnce(current, timeout)
		if err != nil {
			return nil, err
		}
		if code >= 300 && code < 400 && loc != "" {
			u, err := url.Parse(loc)
			if err != nil {
				return nil, fmt.Errorf("bad redirect location %q: %w", loc, err)
			}
			current = u.String()
			continue
		}
		if code != 200 {
			return nil, fmt.Errorf("HTTP %d", code)
		}
		return body, nil
	}
	return nil, fmt.Errorf("too many redirects")
}

// httpsGetOnce —— 一次请求,返回 body / 状态码 / Location。
func httpsGetOnce(rawURL string, timeout time.Duration) ([]byte, int, string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, 0, "", err
	}
	if u.Scheme != "https" {
		return nil, 0, "", fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "443"
	}

	conn, err := dialTLS(host, port, timeout)
	if err != nil {
		return nil, 0, "", err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return nil, 0, "", err
	}

	req := "GET " + u.RequestURI() + " HTTP/1.1\r\n" +
		"Host: " + u.Host + "\r\n" +
		"User-Agent: cccc\r\n" +
		"Accept: application/json\r\n" +
		"Accept-Encoding: gzip, identity\r\n" +
		"Connection: close\r\n" +
		"\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		return nil, 0, "", err
	}

	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	if err != nil {
		return nil, 0, "", err
	}
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "HTTP/") {
		return nil, 0, "", fmt.Errorf("bad status line %q", strings.TrimSpace(line))
	}
	code, err := strconv.Atoi(fields[1])
	if err != nil {
		return nil, 0, "", fmt.Errorf("bad status code %q", fields[1])
	}

	chunked, gzipped := false, false
	length := int64(-1)
	location := ""
	for {
		h, err := br.ReadString('\n')
		if err != nil {
			return nil, 0, "", err
		}
		h = strings.TrimSpace(h)
		if h == "" {
			break
		}
		key, value, ok := strings.Cut(h, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		switch key {
		case "transfer-encoding":
			chunked = strings.Contains(strings.ToLower(value), "chunked")
		case "content-encoding":
			gzipped = strings.Contains(strings.ToLower(value), "gzip")
		case "content-length":
			if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				length = n
			}
		case "location":
			location = value
		}
	}

	var body []byte
	switch {
	case chunked:
		body, err = readChunked(br)
	case length >= 0:
		buf := make([]byte, length)
		_, err = io.ReadFull(br, buf)
		body = buf
	default:
		// Connection: close → 读完即止。
		body, err = io.ReadAll(br)
	}
	if err != nil {
		return nil, 0, "", err
	}
	if gzipped {
		zr, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, 0, "", err
		}
		defer zr.Close()
		body, err = io.ReadAll(zr)
		if err != nil {
			return nil, 0, "", err
		}
	}
	return body, code, location, nil
}

// dialTLS —— 连目标(或经 HTTPS_PROXY 代理)并完成 TLS 握手。
func dialTLS(host, port string, timeout time.Duration) (*tls.Conn, error) {
	cfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	d := &net.Dialer{Timeout: timeout}

	if proxy := proxyHost(); proxy != "" {
		raw, err := d.Dial("tcp", proxy)
		if err != nil {
			return nil, err
		}
		if err := raw.SetDeadline(time.Now().Add(timeout)); err != nil {
			raw.Close()
			return nil, err
		}
		// CONNECT 隧道。
		connect := "CONNECT " + net.JoinHostPort(host, port) + " HTTP/1.1\r\nHost: " + host + "\r\n\r\n"
		if _, err := raw.Write([]byte(connect)); err != nil {
			raw.Close()
			return nil, err
		}
		br := bufio.NewReader(raw)
		line, err := br.ReadString('\n')
		if err != nil {
			raw.Close()
			return nil, err
		}
		if !strings.Contains(line, " 200") {
			raw.Close()
			return nil, fmt.Errorf("proxy CONNECT failed: %s", strings.TrimSpace(line))
		}
		for {
			h, err := br.ReadString('\n')
			if err != nil {
				raw.Close()
				return nil, err
			}
			if strings.TrimSpace(h) == "" {
				break
			}
		}
		conn := tls.Client(raw, cfg)
		if err := conn.Handshake(); err != nil {
			raw.Close()
			return nil, err
		}
		return conn, nil
	}

	conn, err := tls.DialWithDialer(d, "tcp", net.JoinHostPort(host, port), cfg)
	if err != nil {
		return nil, err
	}
	return conn, nil
}

// proxyHost —— 读取 HTTPS_PROXY(没有则直连)。
func proxyHost() string {
	for _, key := range []string{"HTTPS_PROXY", "https_proxy"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			u, err := url.Parse(v)
			if err != nil || u.Host == "" {
				return strings.TrimPrefix(v, "http://")
			}
			if u.Port() == "" {
				return net.JoinHostPort(u.Hostname(), "443")
			}
			return u.Host
		}
	}
	return ""
}

// readChunked —— 解 chunked 传输编码的 body。
func readChunked(br *bufio.Reader) ([]byte, error) {
	var out []byte
	for {
		sizeLine, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		sizeLine = strings.TrimSpace(sizeLine)
		if i := strings.IndexByte(sizeLine, ';'); i >= 0 {
			sizeLine = sizeLine[:i]
		}
		n, err := strconv.ParseInt(strings.TrimSpace(sizeLine), 16, 64)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return out, nil
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(br, buf); err != nil {
			return nil, err
		}
		out = append(out, buf...)
		if _, err := br.Discard(2); err != nil { // 尾部 CRLF
			return nil, err
		}
	}
}
