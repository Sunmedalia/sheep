package tools

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
)

const maxWebBytes = 3 << 20

// In addition to local/private addresses, exclude shared, special-use,
// translation and tunnel ranges that can reach non-public destinations.
var globalIPv6 = netip.MustParsePrefix("2000::/3")
var specialWebRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

func publicWebIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip.Is6() && !globalIPv6.Contains(ip)) {
		return false
	}
	for _, p := range specialWebRanges {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

const maxWebURLBytes = 4096

type webURLLimitKey struct{}

func withWebURLLimit(ctx context.Context, limit int) context.Context {
	if limit <= 0 {
		return ctx
	}
	return context.WithValue(ctx, webURLLimitKey{}, limit)
}

func webURLLimitFromContext(ctx context.Context) int {
	if ctx != nil {
		if limit, ok := ctx.Value(webURLLimitKey{}).(int); ok && limit > 0 {
			return limit
		}
	}
	return maxWebURLBytes
}

func checkWebURL(u *url.URL) error { return checkWebURLSize(u, maxWebURLBytes) }

func checkWebURLSize(u *url.URL, limit int) error {
	if len(u.String()) > limit {
		return fmt.Errorf("encoded URL exceeds %d bytes", limit)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	port := u.Port()
	if (u.Scheme != "https" && u.Scheme != "http") || host == "" || u.User != nil ||
		(port != "" && !(u.Scheme == "https" && port == "443" || u.Scheme == "http" && port == "80")) {
		return fmt.Errorf("expected a public HTTP(S) URL without credentials on the default port")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !publicWebIP(ip) {
			return fmt.Errorf("non-public IP blocked")
		}
	} else if !strings.Contains(host, ".") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		return fmt.Errorf("local hostname blocked")
	}
	return nil
}

// Dialer calls ControlContext for the actual numeric address on each
// connection attempt, including DNS retries. Never delegate DNS to a proxy.
func checkWebDial(_ context.Context, _, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !publicWebIP(ap.Addr()) {
		return fmt.Errorf("non-public destination blocked")
	}
	return nil
}

var webDialer = net.Dialer{Timeout: 6 * time.Second, ControlContext: checkWebDial}
var webClient = &http.Client{
	Timeout: 15 * time.Second,
	Transport: &http.Transport{
		ForceAttemptHTTP2: true, DialContext: webDialer.DialContext,
		TLSHandshakeTimeout: 6 * time.Second, MaxResponseHeaderBytes: 128 << 10,
		IdleConnTimeout: 30 * time.Second, MaxIdleConns: 8,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		// net/http populates Referer before this hook, including the previous query.
		req.Header.Del("Referer")
		if err := req.Context().Err(); err != nil {
			return err
		}
		if len(via) > 5 {
			return fmt.Errorf("too many redirects")
		}
		if via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return fmt.Errorf("HTTPS downgrade blocked")
		}
		return checkWebURLSize(req.URL, webURLLimitFromContext(req.Context()))
	},
}

func getWeb(ctx context.Context, client *http.Client, target string) (finalURL, kind, body string, err error) {
	return getWebWithURLLimit(ctx, client, target, maxWebURLBytes)
}

func getWebWithURLLimit(ctx context.Context, client *http.Client, target string, limit int) (finalURL, kind, body string, err error) {
	if err = ctx.Err(); err != nil {
		return "", "", "", err
	}
	ctx = withWebURLLimit(ctx, limit)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", "", "", fmt.Errorf("invalid URL")
	}
	if err = checkWebURLSize(req.URL, limit); err != nil {
		return "", "", "", err
	}
	req.Header.Set("User-Agent", "Dodo/1.0")
	req.Header.Set("Accept", "text/html, text/plain, text/markdown, application/json, application/xhtml+xml")
	resp, err := client.Do(req)
	if err != nil {
		return "", "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", "", "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	ct := resp.Header.Get("Content-Type")
	kind, params, _ := mime.ParseMediaType(ct)
	limited := &io.LimitedReader{R: resp.Body, N: maxWebBytes + 1}
	var reader io.Reader = limited
	switch kind {
	case "text/html", "application/xhtml+xml":
		// The HTML sniffer only samples the first 1024 bytes. A long ASCII
		// header can hide UTF-8 text, so verify the bounded body before using
		// the default Windows-1252 decoder.
		raw, readErr := io.ReadAll(limited)
		if readErr != nil {
			return "", "", "", readErr
		}
		if limited.N == 0 {
			return "", "", "", fmt.Errorf("page exceeds 3 MiB")
		}
		enc, name, certain := charset.DetermineEncoding(raw, ct)
		if name == "utf-8" || (!certain && name == "windows-1252" && utf8.Valid(raw)) {
			return resp.Request.URL.String(), kind, strings.ToValidUTF8(string(raw), "�"), nil
		}
		reader = enc.NewDecoder().Reader(bytes.NewReader(raw))
	case "text/plain", "text/markdown":
		if label := params["charset"]; label != "" {
			reader, err = charset.NewReaderLabel(label, reader)
			if err != nil {
				return "", "", "", err
			}
		}
	case "application/json":
	default:
		return "", "", "", fmt.Errorf("unsupported response type %q", kind)
	}
	data, err := io.ReadAll(io.LimitReader(reader, maxWebBytes+1))
	if err != nil {
		return "", "", "", err
	}
	if limited.N == 0 || len(data) > maxWebBytes {
		return "", "", "", fmt.Errorf("page exceeds 3 MiB")
	}
	return resp.Request.URL.String(), kind, strings.ToValidUTF8(string(data), "�"), nil
}
