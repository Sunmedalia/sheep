package llm

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/config"
)

const (
	maxSSELineBytes          = 4 * 1024 * 1024 // 4 MiB per SSE data line / event
	maxErrorBodySize         = 64 * 1024
	maxHTTPRetries           = 3
	defaultStreamIdleTimeout = 90 * time.Second
)

// streamIdleTimeout aborts a response body that delivers no progress for this
// long (stalled proxy / half-open TCP). Variable for tests.
var streamIdleTimeout = defaultStreamIdleTimeout

type baseHTTPClient struct {
	id              string
	kind            string
	cfgMu           sync.RWMutex
	cfg             config.LLMProviderConfig
	apiKey          string
	baseURL         string
	expandedSecrets []string
	httpClient      *http.Client
}

// ConfigUpdatable is optionally implemented by providers whose model pricing
// and request settings can be refreshed at runtime without recreating connections.
type ConfigUpdatable interface {
	UpdateConfig(cfg config.LLMProviderConfig)
}

func (b *baseHTTPClient) cfgSnapshot() config.LLMProviderConfig {
	b.cfgMu.RLock()
	defer b.cfgMu.RUnlock()
	return b.cfg
}

// UpdateConfig hot-reloads non-credential runtime fields (model overrides,
// context/output limits, cache TTL) while preserving initialized Headers so
// credential/secret expansion done at provider construction time is never
// clobbered mid-turn; header or URL changes take effect on provider rebuild.
func (b *baseHTTPClient) UpdateConfig(cfg config.LLMProviderConfig) {
	b.cfgMu.Lock()
	b.cfg.DefaultModel = cfg.DefaultModel
	b.cfg.ContextWindow = cfg.ContextWindow
	b.cfg.MaxOutputTokens = cfg.MaxOutputTokens
	b.cfg.PromptCacheTTL = cfg.PromptCacheTTL
	if cfg.TimeoutSec > 0 {
		b.cfg.TimeoutSec = cfg.TimeoutSec
	}
	b.cfg.Models = append([]config.ModelConfig(nil), cfg.Models...)
	b.cfgMu.Unlock()
}

func (b *baseHTTPClient) effectiveStreamIdleTimeout() time.Duration {
	base := streamIdleTimeout
	if base <= 0 {
		return 0
	}
	// Preserve smaller test overrides directly so stall tests run quickly.
	if base < defaultStreamIdleTimeout {
		return base
	}
	if cfgTimeout := time.Duration(b.cfgSnapshot().EffectiveTimeoutSec()) * time.Second; cfgTimeout > base {
		return cfgTimeout
	}
	return base
}

func newBaseHTTPClient(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (*baseHTTPClient, error) {
	base := strings.TrimSpace(cfg.BaseURL)

	base = strings.TrimRight(base, "/")
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, fmt.Errorf("provider %s: invalid baseURL %q", id, base)
	}
	host := strings.ToLower(u.Hostname())
	if !cfg.AllowInsecureHTTP && u.Scheme == "http" && host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return nil, fmt.Errorf("provider %s: remote baseURL must use HTTPS (set allowInsecureHTTP: true for trusted LAN endpoints)", id)
	}
	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: time.Duration(cfg.EffectiveTimeoutSec()) * time.Second,
	}
	if cfg.UseSSHNetwork && strings.TrimSpace(proxyURL) != "" {
		// Fail closed: an explicitly requested SSH-network proxy must never
		// silently degrade to a direct connection from this machine.
		pu, perr := url.Parse(strings.TrimSpace(proxyURL))
		if perr != nil || pu.Host == "" {
			return nil, fmt.Errorf("provider %s: invalid SSH network proxy URL", id)
		}
		tr.Proxy = http.ProxyURL(pu)
	} else {
		tr.Proxy = http.ProxyFromEnvironment
	}
	cloned := cfg
	if len(cfg.Headers) > 0 {
		resolvedHeaders := make(map[string]string, len(cfg.Headers))
		for hk, hv := range cfg.Headers {
			k := strings.TrimSpace(hk)
			if k == "" {
				continue
			}
			resolvedHeaders[k] = hv
		}
		cloned.Headers = resolvedHeaders
	}
	cloned.Models = append([]config.ModelConfig(nil), cfg.Models...)
	return &baseHTTPClient{
		id:      id,
		kind:    strings.ToLower(strings.TrimSpace(cfg.Kind)),
		cfg:     cloned,
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: base,
		httpClient: &http.Client{
			Transport: tr,
		},
	}, nil
}

// hasCustomHeader reports whether cfg.Headers defines a non-empty value for any
// of the given case-insensitive header names (enabling header-only auth).
func (b *baseHTTPClient) hasCustomHeader(names ...string) bool {
	cfg := b.cfgSnapshot()
	for hk, hv := range cfg.Headers {
		if strings.TrimSpace(hv) == "" {
			continue
		}
		for _, want := range names {
			if strings.EqualFold(strings.TrimSpace(hk), want) {
				return true
			}
		}
	}
	return false
}

// secrets returns every credential that must be scrubbed from errors: the API
// key and the values of all configured custom headers (Authorization,
// x-api-key, ...).
func (b *baseHTTPClient) secrets() []string {
	cfg := b.cfgSnapshot()
	out := make([]string, 0, 1+len(cfg.Headers)+len(b.expandedSecrets))
	out = append(out, b.apiKey)
	for _, v := range cfg.Headers {
		out = append(out, v)
	}
	out = append(out, b.expandedSecrets...)
	return out
}

// doWithRetry executes an HTTP request with bounded retry/backoff on transient
// 429/5xx failures BEFORE any response stream is consumed.
func (b *baseHTTPClient) doWithRetry(ctx context.Context, buildReq func() (*http.Request, error), parseErr func(status int, body []byte, hdr http.Header) *APIError) (*http.Response, error) {
	var lastErr error
	for attempt := 0; attempt <= maxHTTPRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		req, err := buildReq()
		if err != nil {
			return nil, err
		}
		cfg := b.cfgSnapshot()
		for hk, hv := range cfg.Headers {
			key := strings.TrimSpace(hk)
			if key == "" {
				continue
			}
			// Preserve provider-required beta flags (e.g. extended-cache-ttl-2025-04-11)
			// by CSV-merging custom anthropic-beta tokens instead of overwriting.
			if strings.EqualFold(key, "anthropic-beta") {
				for _, tok := range strings.Split(hv, ",") {
					if tok = strings.TrimSpace(tok); tok != "" {
						mergeHeaderCSV(req.Header, "anthropic-beta", tok)
					}
				}
				continue
			}
			req.Header.Set(key, hv)
		}
		resp, err := b.httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = fmt.Errorf("%s request failed: %s", b.id, redactSecrets(err.Error(), b.secrets()...))
			if attempt < maxHTTPRetries && isRetryableTransportError(err) {
				if !sleepContext(ctx, retryDelay(attempt, 0)) {
					return nil, ctx.Err()
				}
				continue
			}
			return nil, lastErr
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			resp.Body = newIdleTimeoutBody(resp.Body, b.id, b.effectiveStreamIdleTimeout())
			return resp, nil
		}
		rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
		_ = resp.Body.Close()
		apiErr := parseErr(resp.StatusCode, rawBody, resp.Header)
		if apiErr.Retryable() && attempt < maxHTTPRetries {
			if !sleepContext(ctx, retryDelay(attempt, apiErr.RetryAfter)) {
				return nil, ctx.Err()
			}
			lastErr = apiErr
			continue
		}
		if apiErr != nil && apiErr.Retryable() {
			apiErr.PreStream = true
		}
		return nil, apiErr
	}
	return nil, lastErr
}

// isRetryableTransportError rejects permanent client/TLS/DNS failures and
// full ResponseHeaderTimeout expirations (already waited up to TimeoutSec) so
// we fail fast instead of amplifying 180s waits by 4x.
func isRetryableTransportError(err error) bool {
	if err == nil {
		return false
	}
	var (
		unknownAuth x509.UnknownAuthorityError
		hostErr     x509.HostnameError
		certErr     x509.CertificateInvalidError
		sysRootsErr x509.SystemRootsError
		dnsErr      *net.DNSError
	)
	if errors.As(err, &unknownAuth) || errors.As(err, &hostErr) || errors.As(err, &certErr) || errors.As(err, &sysRootsErr) {
		return false
	}
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound && !dnsErr.Temporary() {
		return false
	}
	if strings.Contains(strings.ToLower(err.Error()), "timeout awaiting response headers") {
		return false
	}
	return true
}

// streamProgressWatcher is optionally implemented by response bodies whose
// idle timeout can be driven by semantic SSE progress instead of raw bytes
// (preventing keepalive pings from extending stalled streams indefinitely).
type streamProgressWatcher interface {
	EnableSemanticTimeout()
	Touch()
}

func touchStreamProgress(r io.Reader) {
	if w, ok := r.(streamProgressWatcher); ok {
		w.Touch()
	}
}

// idleTimeoutBody closes the underlying body when no progress arrives for idle,
// turning a silent stall into a clear, retryable ErrStreamTruncated error.
type idleTimeoutBody struct {
	rc       io.ReadCloser
	provider string
	idle     time.Duration
	mu       sync.Mutex
	timer    *time.Timer
	semantic atomic.Bool
	fired    atomic.Bool
	closed   atomic.Bool
}

func newIdleTimeoutBody(rc io.ReadCloser, provider string, idle time.Duration) io.ReadCloser {
	if idle <= 0 {
		return rc
	}
	b := &idleTimeoutBody{rc: rc, provider: provider, idle: idle}
	b.timer = time.AfterFunc(idle, func() {
		if b.closed.Load() {
			return
		}
		b.fired.Store(true)
		_ = rc.Close()
	})
	return b
}

func (b *idleTimeoutBody) EnableSemanticTimeout() {
	b.semantic.Store(true)
}

func (b *idleTimeoutBody) Touch() {
	if b.closed.Load() || b.fired.Load() {
		return
	}
	b.mu.Lock()
	if !b.closed.Load() && b.timer != nil {
		b.timer.Reset(b.idle)
	}
	b.mu.Unlock()
}

func (b *idleTimeoutBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if b.fired.Load() {
		// Preserve valid trailing bytes that raced with timer expiry at clean EOF.
		if n > 0 && (err == nil || errors.Is(err, io.EOF)) {
			return n, err
		}
		return n, newTruncatedError(b.provider, fmt.Sprintf("no data received for %s; stream aborted", b.idle))
	}
	if n > 0 && !b.semantic.Load() {
		b.Touch()
	}
	return n, err
}

func (b *idleTimeoutBody) Close() error {
	b.closed.Store(true)
	b.mu.Lock()
	if b.timer != nil {
		b.timer.Stop()
	}
	b.mu.Unlock()
	return b.rc.Close()
}

func retryDelay(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		if retryAfter > 60*time.Second {
			return 60 * time.Second
		}
		// Add up to 10% uncorrelated positive jitter to avoid synchronized retry storms.
		jitterMax := max(int64(1), int64(retryAfter/10))
		jitter := time.Duration(rand.Int64N(jitterMax))
		return min(60*time.Second, retryAfter+jitter)
	}
	base := time.Duration(1<<uint(attempt)) * 500 * time.Millisecond
	if base > 8*time.Second {
		base = 8 * time.Second
	}
	// Uncorrelated jitter in [75%, 100%] spreads concurrent subagent/retry bursts.
	jitterSpan := max(int64(1), int64(base/4))
	jitter := time.Duration(rand.Int64N(jitterSpan))
	return base - jitter
}

func parseRetryAfter(hdr http.Header) time.Duration {
	if hdr == nil {
		return 0
	}
	if ms := strings.TrimSpace(hdr.Get("retry-after-ms")); ms != "" {
		if v, err := strconv.ParseFloat(ms, 64); err == nil && v >= 0 {
			if v == 0 {
				return 50 * time.Millisecond
			}
			return time.Duration(v * float64(time.Millisecond))
		}
	}
	if v := strings.TrimSpace(hdr.Get("Retry-After")); v != "" {
		if secs, err := strconv.ParseFloat(v, 64); err == nil && secs >= 0 {
			if secs == 0 {
				return 50 * time.Millisecond
			}
			return time.Duration(secs * float64(time.Second))
		}
		if t, err := http.ParseTime(v); err == nil {
			if d := time.Until(t); d > 0 {
				return d
			}
		}
	}
	// Inspect both request and token rate-limit reset headers (including RFC3339
	// timestamps used by Anthropic) and take the longest required wait so TPM
	// limits are not masked by short RPM reset intervals.
	var maxWait time.Duration
	for _, key := range []string{
		"x-ratelimit-reset-requests",
		"x-ratelimit-reset-tokens",
		"x-ratelimit-reset",
		"anthropic-ratelimit-requests-reset",
		"anthropic-ratelimit-tokens-reset",
	} {
		v := strings.TrimSpace(hdr.Get(key))
		if v == "" {
			continue
		}
		if d := parseResetWait(v); d > maxWait {
			maxWait = d
		}
	}
	return maxWait
}

func parseResetWait(v string) time.Duration {
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return d
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
		return 0
	}
	if secs, err := strconv.ParseFloat(v, 64); err == nil && secs > 0 {
		if secs > 1_000_000_000 { // Unix timestamp
			if d := time.Until(time.Unix(int64(secs), 0)); d > 0 {
				return d
			}
			return 0
		}
		return time.Duration(secs * float64(time.Second))
	}
	return 0
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

type sseEvent struct {
	Event string
	Data  string
}

// scanSSE parses a Server-Sent Events stream with an explicit line-size limit
// (up to maxSSELineBytes) and delivers each complete event to handle.
func scanSSE(ctx context.Context, r io.Reader, handle func(sseEvent) error) error {
	if w, ok := r.(streamProgressWatcher); ok {
		w.EnableSemanticTimeout()
	}
	br := bufio.NewReaderSize(r, 64*1024)
	var (
		eventName string
		dataLines []string
		dataBytes int
	)
	flush := func() error {
		if len(dataLines) == 0 && eventName == "" {
			return nil
		}
		ev := sseEvent{
			Event: eventName,
			Data:  strings.Join(dataLines, "\n"),
		}
		eventName = ""
		dataLines = dataLines[:0]
		dataBytes = 0
		if ev.Data == "" && ev.Event == "" {
			return nil
		}
		return handle(ev)
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, err := readBoundedLine(br, maxSSELineBytes)
		if err != nil && !errors.Is(err, io.EOF) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			var apiErr *APIError
			if errors.As(err, &apiErr) || errors.Is(err, ErrStreamTruncated) || errors.Is(err, ErrStreamLineTooLarge) {
				return err
			}
			// Wrap mid-stream network resets / unexpected EOF as retryable ErrStreamTruncated.
			return newTruncatedError("stream", err.Error())
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			if ferr := flush(); ferr != nil {
				return ferr
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			continue
		}
		if strings.HasPrefix(trimmed, ":") {
			// SSE comment / keepalive — intentionally does NOT reset semantic idle timeout.
		} else if strings.HasPrefix(trimmed, "event:") {
			eventName = strings.TrimSpace(trimmed[len("event:"):])
		} else if strings.HasPrefix(trimmed, "data:") {
			payload := trimmed[len("data:"):]
			if strings.HasPrefix(payload, " ") {
				payload = payload[1:]
			}
			nextBytes := dataBytes + len(payload)
			if len(dataLines) > 0 {
				nextBytes++
			}
			if nextBytes > maxSSELineBytes {
				return fmt.Errorf("%w: sse event data exceeds %d byte limit", ErrStreamLineTooLarge, maxSSELineBytes)
			}
			dataBytes = nextBytes
			dataLines = append(dataLines, payload)
		}
		if errors.Is(err, io.EOF) {
			return flush()
		}
	}
}

func readBoundedLine(br *bufio.Reader, limit int) (string, error) {
	var buf bytes.Buffer
	for {
		frag, isPrefix, err := br.ReadLine()
		if len(frag) > 0 {
			if buf.Len()+len(frag) > limit {
				return "", fmt.Errorf("%w: sse line exceeds %d byte limit", ErrStreamLineTooLarge, limit)
			}
			buf.Write(frag)
		}
		if err != nil {
			return buf.String(), err
		}
		if !isPrefix {
			return buf.String(), nil
		}
	}
}

// NewProvider instantiates a concrete streaming Provider for providerID.
// Callers that need ${env:VAR} / ${secret:KEY} expansion should use
// NewProviderWithSecrets or pre-expand once via config.ExpandProviderConfigHeaders
// so secret values containing template-like text are never double-expanded.
func NewProvider(providerID string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (Provider, error) {
	return newProviderDirect(providerID, cfg, apiKey, proxyURL)
}

// NewProviderWithSecrets instantiates a concrete streaming Provider while
// expanding ${env:VAR} and ${secret:KEY} placeholders in cfg.Headers exactly once.
func NewProviderWithSecrets(providerID string, cfg config.LLMProviderConfig, apiKey, proxyURL string, secrets map[string]string) (Provider, error) {
	if len(cfg.Headers) > 0 {
		cfg = config.ExpandProviderConfigHeaders(cfg, secrets)
	}
	return newProviderDirect(providerID, cfg, apiKey, proxyURL)
}

func newProviderDirect(providerID string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (Provider, error) {
	kind := strings.ToLower(strings.TrimSpace(cfg.Kind))
	switch kind {
	case "anthropic":
		return NewAnthropicProvider(providerID, cfg, apiKey, proxyURL)
	case "openai-chat":
		return NewOpenAIChatProvider(providerID, cfg, apiKey, proxyURL)
	case "openai-responses":
		return NewOpenAIResponsesProvider(providerID, cfg, apiKey, proxyURL)
	case "gemini":
		return NewGeminiProvider(providerID, cfg, apiKey, proxyURL)
	default:
		return nil, fmt.Errorf("unsupported provider kind %q", cfg.Kind)
	}
}

// TestConnection runs a minimal 1-turn smoke completion against p to verify
// endpoint reachability, TLS, authentication, and model availability.
func TestConnection(ctx context.Context, p Provider, model string) (reply string, elapsed time.Duration, usage Usage, err error) {
	start := time.Now()
	var sb strings.Builder
	req := StreamRequest{
		Model: model,
		SystemSections: []SystemSection{
			{Text: "Reply with OK only."},
		},
		Messages: []Message{
			{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "Reply with OK."}}},
		},
		MaxOutputTokens: 32,
	}
	u, _, err := p.Stream(ctx, req, func(ev StreamEvent) {
		if ev.Kind == EventTextDelta && sb.Len() < 256 {
			sb.WriteString(ev.Text)
		}
	})
	return strings.TrimSpace(sb.String()), time.Since(start), u, err
}
