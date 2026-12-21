package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/config"
)

func TestWebLive(t *testing.T) {
	if os.Getenv("DODO_TEST_LIVE_WEB") != "1" {
		t.Skip("opt in with DODO_TEST_LIVE_WEB=1")
	}
	for _, tc := range []struct {
		tool           Tool
		args, expected string
	}{
		{WebSearchTool{}, `{"query":"golang documentation","limit":3}`, ""},
		{WebSearchTool{}, `{"query":"Go 语言 官方文档","limit":3}`, ""},
		{WebFetchTool{}, `{"url":"https://go.dev/doc/"}`, "The Go programming language is an open source project"},
		{WebFetchTool{}, `{"url":"https://skills.sh/api/search?q=testing&limit=3"}`, ""},
	} {
		t.Run(tc.args, func(t *testing.T) {
			t.Parallel()
			out := tc.tool.Execute(t.Context(), &ExecContext{}, json.RawMessage(tc.args))
			if out.IsError {
				t.Fatal(out.Text)
			}
			_, body, ok := strings.Cut(out.Text, "\n")
			if !ok || !strings.Contains(body, tc.expected) {
				t.Fatalf("unexpected content %.500s", out.Text)
			}
			if tc.tool.Name() == "web_search" {
				lines := strings.Split(strings.TrimSpace(body), "\n")
				if len(lines) < 3 || !strings.HasPrefix(lines[0], "1. ") || strings.Contains(body, "\n4. ") {
					t.Fatalf("bad result list %.500s", body)
				}
				official := false
				for _, line := range lines {
					if !strings.HasPrefix(line, "https://") && !strings.HasPrefix(line, "http://") {
						continue
					}
					u, err := url.Parse(line)
					if err != nil || checkWebURL(u) != nil {
						t.Fatalf("bad result URL %q", line)
					}
					switch u.Hostname() {
					case "go.dev", "pkg.go.dev", "golang.google.cn", "golang.org":
						official = true
					}
				}
				if !official {
					t.Fatalf("missing Go reference in %.500s", body)
				}
			} else if tc.expected == "" {
				var resp struct{ Skills []struct{ SkillID string } }
				if err := json.Unmarshal([]byte(body), &resp); err != nil || len(resp.Skills) == 0 || resp.Skills[0].SkillID == "" {
					t.Fatalf("invalid skills response %.300s", body)
				}
			}
		})
	}
}

func TestWebDestinations(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1", "http://[::ffff:192.168.1.1]", "http://[::1]", "https://169.254.169.254", "https://100.64.1.1", "http://[fc00::1]", "http://[64:ff9b::7f00:1]", "https://a:b@example.org", "http://localhost", "file:///test", "https://example.org:8080"} {
		u, err := url.Parse(raw)
		if err == nil && checkWebURL(u) == nil {
			t.Errorf("allowed %s", raw)
		}
	}
	if checkWebDial(context.Background(), "tcp", "10.0.0.1:443", nil) == nil || checkWebDial(context.Background(), "tcp", "1.1.1.1:443", nil) != nil {
		t.Error("dial filtering failed")
	}
	origin, _ := http.NewRequest("GET", "https://example.org", nil)
	for _, target := range []string{"https://127.0.0.1", "http://example.org"} {
		req, _ := http.NewRequest("GET", target, nil)
		if webClient.CheckRedirect(req, []*http.Request{origin}) == nil {
			t.Errorf("allowed redirect to %s", target)
		}
	}
}

func TestWebParsing(t *testing.T) {
	link := "https://go.dev/doc/"
	item := `<li class="b_algo"><h2><a href="https://www.bing.com/ck/a?u=a1` + base64.RawURLEncoding.EncodeToString([]byte(link)) + `">Go &amp; docs<span hidden>IGNORE</span></a></h2><p>Go <b>标准库</b><span style="display:none">INJECT</span></p></li>`
	cnItem := `<li class="b_algo"><h2><a href="https://CN.BING.COM/ck/a?u=a1` + base64.RawURLEncoding.EncodeToString([]byte("https://pkg.go.dev/")) + `">Pkg</a></h2><p>Docs</p></li>`
	got := parseWebResults("<ol>"+item+item+cnItem+`<li class="b_algo"><h2><a href="javascript:bad()">bad</a></h2></li></ol>`, "Bing", 5)
	if got != "1. Go & docs\nhttps://go.dev/doc/\nGo 标准库\n2. Pkg\nhttps://pkg.go.dev/\nDocs\n" {
		t.Fatal(got)
	}
	page := pageText("<title>文档</title><nav>menu</nav><main><h1>Intro</h1><p>hello <b>world</b></p><script>bad()</script></main><footer>copyright</footer>")
	if page != "文档\nIntro\nhello world" {
		t.Fatal(page)
	}
}

func TestWebPermission(t *testing.T) {
	reg := DefaultRegistry()
	for name, args := range map[string]string{"web_search": `{"query":"test"}`, "web_fetch": `{"url":"https://example.org/"}`} {
		tool, ok := reg.Get(name)
		if !ok || !tool.ReadOnly() || !json.Valid(tool.Schema()) {
			t.Fatal(name)
		}
		out := tool.Execute(t.Context(), &ExecContext{RequireCommandPermission: true}, json.RawMessage(args))
		if !out.IsError || !strings.Contains(out.Text, "denied") {
			t.Fatal(out)
		}
	}
}

func TestWebBounds(t *testing.T) {
	content := strings.Repeat("文", 12000) + "末尾"
	first := webPageOutput("example.org", "https://example.org", content, 0)
	second := webPageOutput("example.org", "https://example.org", content, 12000)
	if !strings.Contains(first.Text, "offset=12000") || strings.Contains(first.Text, "末尾") || !strings.HasSuffix(second.Text, "\n末尾") {
		t.Fatal("incorrect character offset")
	}
	for _, tc := range []struct {
		mime         string
		status, size int
	}{
		{"application/octet-stream", 200, 1}, {"text/plain", 429, 0}, {"text/html", 200, maxWebBytes + 1},
	} {
		client := &http.Client{Transport: handlerRoundTripper{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", tc.mime)
			w.WriteHeader(tc.status)
			w.Write([]byte(strings.Repeat("x", tc.size)))
		})}}
		if _, _, _, err := getWeb(t.Context(), client, "https://example.org"); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
}

type webTestTransport func(*http.Request) *http.Response

func (f webTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp := f(r)
	resp.Request = r
	return resp, nil
}

func webFixture(kind, body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {kind}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestWebRedirectPrivacyAndCharset(t *testing.T) {
	for _, kind := range []string{"text/plain", "text/markdown"} {
		client := &http.Client{CheckRedirect: webClient.CheckRedirect, Transport: webTestTransport(func(r *http.Request) *http.Response {
			if r.URL.Host == "a.example.org" {
				resp := webFixture("text/plain", "")
				resp.StatusCode = 302
				resp.Header.Set("Location", "https://b.example.org/doc")
				return resp
			}
			if r.Referer() != "" {
				t.Fatalf("redirect leaked Referer %q", r.Referer())
			}
			return webFixture(kind+"; charset=GBK", "\xd6\xd0\xce\xc4")
		})}
		final, _, body, err := getWeb(t.Context(), client, "https://a.example.org/docs?q=sample#section")
		if err != nil || final != "https://b.example.org/doc" || body != "中文" {
			t.Fatalf("final=%s body=%q err=%v", final, body, err)
		}
	}
}

func TestWebArticleVisibility(t *testing.T) {
	for input, want := range map[string]string{
		"<main>index</main><article>one</article><article>two</article>":                                   "index\none\ntwo",
		"<article>first</article><main>body<article>nested</article></main><article hidden>hide</article>": "first\nbody\nnested",
		"<article>first</article><article>second</article>":                                                "first\nsecond",
		"<main hidden>hidden</main><main>visible</main>":                                                   "visible",
		"<div hidden><main>hidden</main></div><article>visible</article>":                                  "visible",
		"<article>one<article>nested</article></article><article>last</article>":                           "one\nnested\nlast",
		`<main>yes<span hidden>no</span><span aria-hidden='true'>no</span><div style='color:red; DISPLAY: none !important'>no</div><div style='/*c*/display:/*c*/none'>no</div><div style='content:"/*";display:none'>no</div><div style='/*unclosed;visibility:hidden'>still-yes</div><p style='visibility:hidden'>no</p></main>`: "yes\nstill-yes",
	} {
		if got := pageText(input); got != want {
			t.Errorf("%s: got %q want %q", input, got, want)
		}
	}
}

func TestWebSearchProviders(t *testing.T) {
	const query = "{\"query\":\"Go 中文 & API\",\"limit\":4}"
	const ddg = "<div class='result results_links'><a class='result__a' href='//duckduckgo.com/l/?uddg=https%3A%2F%2Fgo.dev%2Fdoc%2F'>Go Docs</a><a class='result__snippet'>Go documentation</a></div><div class='result'><a class='result__a' href='https://example.org/'>Extra</a></div>"
	for _, tc := range []struct {
		name, provider string
		reject         int
		hosts          []string
		success        bool
	}{
		{"fallback", "auto", 0, []string{"www.bing.com", "html.duckduckgo.com"}, true},
		{"pinned", "bing", 0, []string{"www.bing.com"}, false},
		{"ddg", "duckduckgo", 0, []string{"html.duckduckgo.com"}, true},
		{"invalid", "typo", 0, nil, false},
		{"reject first", "", 1, nil, false},
		{"reject second", "", 2, []string{"www.bing.com"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hosts []string
			client := &http.Client{Transport: webTestTransport(func(r *http.Request) *http.Response {
				if r.URL.Query().Get("q") != "Go 中文 & API" {
					t.Fatal(r.URL)
				}
				hosts = append(hosts, r.URL.Host)
				if r.URL.Host == "www.bing.com" {
					resp := webFixture("text/plain", "rate limit")
					resp.StatusCode = 429
					return resp
				}
				return webFixture("text/html; charset=utf-8", ddg)
			})}
			host := agent.NewLocalHostEnv(t.TempDir(), false, false)
			prompts := 0
			host.PermissionFn = func(_ context.Context, _ acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
				prompts++
				if prompts == tc.reject {
					return acp.SelectedPermissionResult("reject_once"), nil
				}
				return acp.SelectedPermissionResult("allow_once"), nil
			}
			ec := &ExecContext{Host: host, Web: config.NativeWebConfig{RequirePermission: true, SearchProvider: tc.provider, MaxResults: 1}}
			out := searchWeb(t.Context(), ec, json.RawMessage(query), client)
			if !slices.Equal(hosts, tc.hosts) || out.IsError == tc.success || (tc.reject > 0 && prompts != tc.reject) {
				t.Fatalf("hosts=%v prompts=%d output=%+v", hosts, prompts, out)
			}
			if tc.success && (!strings.Contains(out.Text, "Go Docs\nhttps://go.dev/doc/\nGo documentation") || strings.Contains(out.Text, "Extra")) {
				t.Fatal(out.Text)
			}
		})
	}
}

func TestWebDisabledEvenInBypass(t *testing.T) {
	enabled := false
	ec := &ExecContext{BypassPermissions: true, Web: config.NativeWebConfig{Enabled: &enabled, TimeoutSeconds: 3}}
	if ec.webHTTPClient().Timeout != 3*time.Second {
		t.Fatal("timeout ignored")
	}
	for _, tool := range []Tool{WebSearchTool{}, WebFetchTool{}} {
		out := tool.Execute(t.Context(), ec, nil)
		if !out.IsError || !strings.Contains(out.Text, "disabled") {
			t.Fatal(out)
		}
	}
}

func TestWebHTMLLongASCIIHead(t *testing.T) {
	for _, tc := range []struct{ kind, meta, body string }{
		{"text/html", "", "中文文档"},
		{"text/html; charset=gbk", "", "\xd6\xd0\xce\xc4\xce\xc4\xb5\xb5"},
		{"text/html", "<meta charset='gbk'>", "\xd6\xd0\xce\xc4\xce\xc4\xb5\xb5"},
	} {
		client := &http.Client{Transport: webTestTransport(func(*http.Request) *http.Response {
			return webFixture(tc.kind, "<head>"+tc.meta+strings.Repeat(" ", 1200)+"</head><main>"+tc.body+"</main>")
		})}
		_, _, html, err := getWeb(t.Context(), client, "https://example.org/")
		if err != nil || pageText(html) != "中文文档" {
			t.Fatalf("%s %s: text=%q err=%v", tc.kind, tc.meta, pageText(html), err)
		}
	}
}

func TestWebLongSearchQueries(t *testing.T) {
	for _, query := range []string{strings.Repeat("字", 460), strings.Repeat("文", 512), strings.Repeat("𠮷", 512)} {
		calls := 0
		client := &http.Client{Transport: webTestTransport(func(r *http.Request) *http.Response {
			calls++
			if r.URL.Query().Get("q") != query {
				t.Fatal("query truncated")
			}
			if checkWebURL(r.URL) == nil {
				t.Fatal("ordinary URL size limit was relaxed")
			}
			if calls == 1 {
				resp := webFixture("text/plain", "")
				resp.StatusCode = 429
				return resp
			}
			return webFixture("text/html", "<div class='result'><a class='result__a' href='https://go.dev/'>Go</a></div>")
		})}
		raw, _ := json.Marshal(map[string]string{"query": query})
		out := searchWeb(t.Context(), &ExecContext{}, raw, client)
		if out.IsError || calls != 2 {
			t.Fatalf("calls=%d: %s", calls, out.Text)
		}
	}
}

func TestWebCancellationStopsFallback(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	client := &http.Client{Transport: webTestTransport(func(r *http.Request) *http.Response {
		calls++
		cancel()
		resp := webFixture("text/plain", "")
		resp.StatusCode = 429
		return resp
	})}
	out := searchWeb(ctx, &ExecContext{}, json.RawMessage("{\"query\":\"Go\"}"), client)
	if !out.IsError || calls != 1 {
		t.Fatalf("canceled search made %d requests: %+v", calls, out)
	}
}

func TestWebLongSearchRedirectAndUniquePermissionIDs(t *testing.T) {
	query := strings.Repeat("文", 512)
	client := &http.Client{
		CheckRedirect: webClient.CheckRedirect,
		Transport: webTestTransport(func(r *http.Request) *http.Response {
			if r.URL.Host == "www.bing.com" {
				resp := webFixture("text/plain", "")
				resp.StatusCode = 302
				resp.Header.Set("Location", "https://cn.bing.com/search?q="+url.QueryEscape(query))
				return resp
			}
			return webFixture("text/html", `<ol><li class="b_algo"><h2><a href="https://go.dev/">Go</a></h2><p>Docs</p></li></ol>`)
		}),
	}
	raw, _ := json.Marshal(map[string]string{"query": query})
	out := searchWeb(t.Context(), &ExecContext{}, raw, client)
	if out.IsError || !strings.Contains(out.Text, "https://go.dev/") {
		t.Fatalf("long search redirect failed: %+v", out)
	}

	host := agent.NewLocalHostEnv(t.TempDir(), false, false)
	var ids []string
	host.PermissionFn = func(_ context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
		ids = append(ids, req.ToolCall.ToolCallID)
		return acp.SelectedPermissionResult("reject_once"), nil
	}
	ec := &ExecContext{Host: host, Web: config.NativeWebConfig{RequirePermission: true}}
	for _, q := range []string{`{"query":"中文搜索"}`, `{"query":"日本搜索"}`} {
		denied := WebSearchTool{}.Execute(t.Context(), ec, json.RawMessage(q))
		if !denied.IsError || denied.Metadata["permissionDenied"] != true {
			t.Fatalf("expected permissionDenied metadata, got %+v", denied)
		}
	}
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("expected unique ToolCallIDs, got %v", ids)
	}

	fetchClient := &http.Client{
		CheckRedirect: webClient.CheckRedirect,
		Transport: webTestTransport(func(r *http.Request) *http.Response {
			if r.URL.Host == "old.example.org" {
				resp := webFixture("text/plain", "")
				resp.StatusCode = 302
				resp.Header.Set("Location", "https://final.example.org/doc")
				return resp
			}
			return webFixture("text/plain", "hello")
		}),
	}
	outHost := fetchWeb(t.Context(), &ExecContext{}, json.RawMessage(`{"url":"https://old.example.org/start"}`), fetchClient)
	if outHost.IsError || outHost.Title != "Read final.example.org" {
		t.Fatalf("unexpected post-redirect title: %+v", outHost)
	}
}
