// Package router resolves model aliases to upstream targets and forwards
// chat completion requests to OpenAI-compatible providers.
package router

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/velocebackend/llm_gateway/internal/config"
	"github.com/velocebackend/llm_gateway/internal/openai"
)

// maxUpstreamBody caps how much of a non-streaming upstream body is buffered.
const maxUpstreamBody = 32 << 20

// Response headers copied from the upstream to the client.
var forwardedHeaders = []string{"Content-Type", "X-Request-Id", "Openai-Processing-Ms", "Retry-After"}

// Router owns the route table, provider settings and one HTTP client per
// provider (each with that provider's connect timeout).
type Router struct {
	routes    map[string]config.Route
	providers map[string]config.Provider
	clients   map[string]*http.Client
}

// New builds a Router from a validated config.
func New(cfg *config.Config) *Router {
	r := &Router{
		routes:    cfg.ModelRoutes,
		providers: cfg.Providers,
		clients:   make(map[string]*http.Client, len(cfg.Providers)),
	}
	for name, p := range cfg.Providers {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.DialContext = (&net.Dialer{Timeout: p.ConnectTimeout(), KeepAlive: 30 * time.Second}).DialContext
		transport.TLSHandshakeTimeout = p.ConnectTimeout()
		transport.MaxIdleConns = 256
		transport.MaxIdleConnsPerHost = 64
		transport.IdleConnTimeout = 90 * time.Second
		r.clients[name] = &http.Client{Transport: transport}
	}
	return r
}

// Route returns the route for a model alias.
func (r *Router) Route(alias string) (config.Route, bool) {
	route, ok := r.routes[alias]
	return route, ok
}

// Attempt outcomes. Every outcome except OutcomeServed, OutcomeFailed and
// OutcomeCanceled lets the request fail over to the next target.
const (
	OutcomeServed      = "served"       // response (any status) passed to the client
	OutcomeRateLimited = "rate_limited" // upstream 429
	OutcomeUpstream    = "upstream_error"
	OutcomeAuthFailed  = "auth_failed" // upstream 401/403: the gateway's credentials
	OutcomeTimeout     = "timeout"     // connect or first-byte timeout
	OutcomeUnavailable = "unavailable" // connection failure
	OutcomeCanceled    = "canceled"    // the client went away
	OutcomeFailed      = "failed"      // gateway-side error (config, encoding)
)

// Attempt records one try against one target.
type Attempt struct {
	Target  config.Target
	Status  int // upstream HTTP status, 0 when no response arrived
	Outcome string
	Latency time.Duration
	// Sent is true when the whole request reached the provider. A failed
	// attempt that was sent (for example a first-byte timeout) may still be
	// processed and billed by the provider even though another target served
	// the client.
	Sent bool
	// RetryAfter is the provider's Retry-After in seconds, 0 if none.
	RetryAfter int
}

// MayBeBilled reports whether the provider may charge for this attempt even
// though it did not serve the client: the request reached it and it either
// never answered (timeout, dropped connection) or answered 200 with a body
// that never arrived. Explicit error statuses (429, 5xx, 401) are not billed.
func (a Attempt) MayBeBilled() bool {
	return a.Sent && a.Outcome != OutcomeServed && (a.Status == 0 || a.Status == http.StatusOK)
}

// Result describes the outcome of forwarding one request.
type Result struct {
	// Target is the target whose response the client received.
	Target    config.Target
	Status    int
	Usage     openai.Usage
	Estimated bool
	// Committed is true once response headers were written to the client;
	// after that no error envelope (or failover) is possible.
	Committed bool
	// Attempts lists every target tried, in order.
	Attempts []Attempt
}

// CostUSD prices the request with the serving target's per-1M token prices,
// rounded to 6 decimal places.
func (res Result) CostUSD() float64 {
	return res.Target.CostUSD(res.Usage.PromptTokens, res.Usage.CompletionTokens)
}

// StreamHook rewrites streamed chunks on their way to the client.
type StreamHook interface {
	// Chunk returns the payload to send in place of an SSE data payload.
	Chunk(payload []byte) []byte
	// Final returns extra payloads to send before the stream terminates.
	Final() [][]byte
}

// Hooks transform successful upstream responses before the client sees
// them. Usage accounting always reads the original upstream bytes.
type Hooks struct {
	Body   func([]byte) []byte // non-streaming 200 response body
	Stream StreamHook          // streaming 200 response chunks
}

// Options tune one Forward call.
type Options struct {
	// ClientWantsUsage keeps the final usage-only stream chunk; otherwise the
	// gateway consumes it (it always asks the upstream for usage).
	ClientWantsUsage bool
	Hooks            Hooks
	// OnFailover, if set, is called before moving from one target to the next.
	OnFailover func(failed Attempt, next config.Target)
}

// Forward sends req to targets in order and writes the first usable upstream
// response to w. It moves to the next target on 429, 500, 502, 503, a
// provider 401/403, a connection failure, or a connect/first-byte timeout,
// but never once anything was written to the client, and never after the
// client went away.
//
// A route with a single target keeps that target's own response or error
// (for example its 503 body). When a longer chain is exhausted, Forward
// returns an all_providers_failed error.
//
// If the returned error is an *openai.APIError and Result.Committed is false,
// the caller should write it to the client. Errors after commit (for example a
// stream interrupted mid-way) are informational only.
func (r *Router) Forward(ctx context.Context, w http.ResponseWriter, req *openai.ChatRequest, targets []config.Target, opts Options) (Result, error) {
	if len(targets) == 0 {
		return Result{}, openai.NewError(http.StatusInternalServerError, openai.TypeServer, "no_targets", "route has no targets")
	}
	var (
		attempts []Attempt
		res      Result
		err      error
	)
	single := len(targets) == 1
	for i, target := range targets {
		if ctx.Err() != nil {
			res, err = Result{}, ctx.Err() // client went away: start nothing new
			break
		}
		start := time.Now()
		var a Attempt
		res, a, err = r.attempt(ctx, w, req, target, opts, single, len(attempts)+1)
		a.Latency = time.Since(start)
		attempts = append(attempts, a)
		if single || !retryable(a.Outcome) {
			break
		}
		if i+1 < len(targets) {
			if opts.OnFailover != nil {
				opts.OnFailover(a, targets[i+1])
			}
			continue
		}
		res, err = Result{}, allFailedError(attempts)
		if secs := shortestRetryAfter(attempts); secs > 0 && allOutcome(attempts, OutcomeRateLimited) {
			w.Header().Set("Retry-After", strconv.Itoa(secs))
		}
	}
	res.Attempts = attempts
	if !res.Committed && len(attempts) > 0 {
		// The gateway is about to write its own error; say how far it got.
		w.Header().Set("X-Gateway-Attempts", strconv.Itoa(len(attempts)))
	}
	return res, err
}

func retryable(outcome string) bool {
	switch outcome {
	case OutcomeRateLimited, OutcomeUpstream, OutcomeAuthFailed, OutcomeTimeout, OutcomeUnavailable:
		return true
	}
	return false
}

// allFailedError reports an exhausted chain: 429 if every attempt was
// rate-limited, 504 if every attempt timed out, else 502.
func allFailedError(attempts []Attempt) *openai.APIError {
	status := http.StatusBadGateway
	switch {
	case allOutcome(attempts, OutcomeRateLimited):
		status = http.StatusTooManyRequests
	case allOutcome(attempts, OutcomeTimeout):
		status = http.StatusGatewayTimeout
	}
	parts := make([]string, len(attempts))
	for i, a := range attempts {
		parts[i] = a.Target.Provider + " " + a.Outcome
		if a.Status != 0 {
			parts[i] += fmt.Sprintf(" (%d)", a.Status)
		}
	}
	return openai.NewError(status, openai.TypeUpstream, "all_providers_failed",
		fmt.Sprintf("all %d providers failed: %s", len(attempts), strings.Join(parts, ", ")))
}

func allOutcome(attempts []Attempt, outcome string) bool {
	for _, a := range attempts {
		if a.Outcome != outcome {
			return false
		}
	}
	return true
}

// shortestRetryAfter returns the smallest Retry-After (seconds) any attempt
// reported, or 0 when none did.
func shortestRetryAfter(attempts []Attempt) int {
	best := 0
	for _, a := range attempts {
		if a.RetryAfter > 0 && (best == 0 || a.RetryAfter < best) {
			best = a.RetryAfter
		}
	}
	return best
}

// parseRetryAfter reads a Retry-After header given in seconds or as an HTTP
// date, rounded up to whole seconds; 0 means absent or unparsable.
func parseRetryAfter(v string, now time.Time) int {
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
		return max(secs, 0)
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return int((d + time.Second - 1) / time.Second)
		}
	}
	return 0
}

// failoverStatuses are upstream statuses that let a request move on.
var failoverStatuses = map[int]string{
	http.StatusTooManyRequests:     OutcomeRateLimited,
	http.StatusInternalServerError: OutcomeUpstream,
	http.StatusBadGateway:          OutcomeUpstream,
	http.StatusServiceUnavailable:  OutcomeUpstream,
}

// attempt sends req to one target and describes the try. With passThrough (a
// single-target route) failover-eligible upstream responses are relayed as
// they are; otherwise they are drained and reported by outcome. Nothing is put
// on w unless this attempt commits a response, so a failed attempt leaves no
// headers behind. attemptNo is reported in X-Gateway-Attempts on commit.
func (r *Router) attempt(ctx context.Context, w http.ResponseWriter, req *openai.ChatRequest, target config.Target, opts Options, passThrough bool, attemptNo int) (Result, Attempt, error) {
	res := Result{Target: target}
	a := Attempt{Target: target, Outcome: OutcomeFailed}
	p, ok := r.providers[target.Provider]
	if !ok {
		return res, a, openai.NewError(http.StatusInternalServerError, openai.TypeServer, "unknown_provider",
			fmt.Sprintf("route references unknown provider %q", target.Provider))
	}

	up := *req
	up.Model = target.Model
	if up.Stream && p.RequestsStreamUsage() {
		so := openai.StreamOptions{}
		if req.StreamOptions != nil {
			so = *req.StreamOptions
		}
		so.IncludeUsage = true
		up.StreamOptions = &so
	}
	body, err := json.Marshal(up)
	if err != nil {
		return res, a, fmt.Errorf("encode upstream request: %w", err)
	}

	parent := ctx
	ctx, wd, stop := newWatchdog(parent, p.Timeout())
	defer stop()
	var sent atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				sent.Store(true)
			}
		},
	})

	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return res, a, fmt.Errorf("build upstream request: %w", err)
	}
	hreq.Header.Set("Content-Type", "application/json")
	if up.Stream {
		hreq.Header.Set("Accept", "text/event-stream")
	} else {
		hreq.Header.Set("Accept", "application/json")
	}
	if p.APIKey != "" {
		hreq.Header.Set("Authorization", "Bearer "+p.APIKey)
	}

	resp, err := r.clients[target.Provider].Do(hreq)
	a.Sent = sent.Load()
	if err != nil {
		a.Outcome = classify(parent, wd, err, OutcomeUnavailable)
		return res, a, transportError(parent, wd, target, err)
	}
	defer resp.Body.Close()
	a.Sent = true
	res.Status, a.Status = resp.StatusCode, resp.StatusCode
	a.RetryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
	wd.kick()
	x := exchange{parent: parent, wd: wd, body: watchedBody{resp.Body, wd}, header: responseHeaders(resp.Header, target, attemptNo)}

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		// The provider rejected the gateway's own credentials. Relaying the
		// 401/403 would tell the client its virtual key is wrong.
		drain(x.body)
		a.Outcome = OutcomeAuthFailed
		return res, a, openai.NewError(http.StatusBadGateway, openai.TypeUpstream, "upstream_auth_failed",
			fmt.Sprintf("provider %q rejected the gateway's credentials (status %d)", target.Provider, resp.StatusCode))
	}
	if outcome, ok := failoverStatuses[resp.StatusCode]; ok && !passThrough {
		drain(x.body)
		a.Outcome = outcome
		return res, a, nil
	}

	if !up.Stream || resp.StatusCode != http.StatusOK {
		res, err = r.forwardBuffered(x, w, req, resp.StatusCode, res, opts.Hooks.Body)
	} else {
		res, err = r.forwardStream(x, w, req, res, opts)
	}
	if !res.Committed {
		// Nothing reached the client (the body failed to arrive or was too
		// large), so this target may still be skipped.
		fallback := OutcomeUnavailable // the body broke off
		var apiErr *openai.APIError
		if errors.As(err, &apiErr) && apiErr.Code == "upstream_response_too_large" {
			fallback = OutcomeUpstream
		}
		a.Outcome = classify(parent, wd, err, fallback)
		return res, a, err
	}
	a.Outcome = OutcomeServed
	return res, a, err
}

// responseHeaders are the headers sent to the client when an attempt
// commits: selected upstream headers plus the gateway's own.
func responseHeaders(up http.Header, target config.Target, attemptNo int) http.Header {
	h := http.Header{}
	for _, k := range forwardedHeaders {
		if v := up.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	for k, v := range up {
		if strings.HasPrefix(k, "X-Ratelimit-") {
			h[k] = v
		}
	}
	h.Set("X-Gateway-Provider", target.Provider)
	h.Set("X-Gateway-Model", target.Model)
	h.Set("X-Gateway-Attempts", strconv.Itoa(attemptNo))
	return h
}

// drain discards a little of a failed response so the connection can be reused.
func drain(body io.Reader) { _, _ = io.Copy(io.Discard, io.LimitReader(body, 64<<10)) }

// classify labels a failed exchange: the client going away, a timeout
// (watchdog or network), or else fallback.
func classify(parent context.Context, wd *watchdog, err error, fallback string) string {
	var ne net.Error
	switch {
	case parent.Err() != nil:
		return OutcomeCanceled
	case wd.timedOut(), errors.As(err, &ne) && ne.Timeout():
		return OutcomeTimeout
	}
	return fallback
}

// exchange is the state of one upstream round trip shared by the forwarders.
type exchange struct {
	parent context.Context // the client's context
	wd     *watchdog
	body   io.Reader   // upstream body; every read re-arms the watchdog
	header http.Header // response headers to send on commit
}

// applyHeaders puts the exchange's response headers on w, just before commit.
func (x exchange) applyHeaders(w http.ResponseWriter) {
	h := w.Header()
	for k, v := range x.header {
		h[k] = v
	}
}

func (r *Router) forwardBuffered(x exchange, w http.ResponseWriter, req *openai.ChatRequest, status int, res Result, transform func([]byte) []byte) (Result, error) {
	data, err := io.ReadAll(io.LimitReader(x.body, maxUpstreamBody+1))
	if err != nil {
		return res, transportError(x.parent, x.wd, res.Target, err)
	}
	if len(data) > maxUpstreamBody {
		return res, openai.NewError(http.StatusBadGateway, openai.TypeUpstream, "upstream_response_too_large",
			fmt.Sprintf("provider %q returned more than %d MiB", res.Target.Provider, maxUpstreamBody>>20))
	}
	if status == http.StatusOK {
		var parsed openai.ChatResponse
		if json.Unmarshal(data, &parsed) == nil && parsed.Usage != nil {
			res.Usage = *parsed.Usage
		} else {
			completion := 0
			for _, c := range parsed.Choices {
				completion += len(c.Message.Content)
			}
			res.Usage = estimate(req, completion)
			res.Estimated = true
		}
		if transform != nil {
			data = transform(data)
		}
	}
	x.applyHeaders(w)
	w.WriteHeader(status)
	res.Committed = true
	_, err = w.Write(data)
	return res, err
}

func (r *Router) forwardStream(x exchange, w http.ResponseWriter, req *openai.ChatRequest, res Result, opts Options) (Result, error) {
	hook := opts.Hooks.Stream
	flusher, _ := w.(http.Flusher)
	x.applyHeaders(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	res.Committed = true
	if flusher != nil {
		flusher.Flush()
	}

	var (
		completionBytes int
		gotUsage        bool
		event           [][]byte
		writeErr        error
		finalized       bool
	)
	write := func(b []byte) {
		if writeErr == nil {
			_, writeErr = w.Write(b)
		}
	}
	// finalize sends the hook's held-back payloads, once, before the stream ends.
	finalize := func() {
		if hook == nil || finalized {
			return
		}
		finalized = true
		for _, p := range hook.Final() {
			write([]byte("data: "))
			write(p)
			write([]byte("\n\n"))
		}
	}
	emit := func() {
		if len(event) == 0 {
			return
		}
		lines := event
		event = nil
		suppress, done := false, false
		for _, line := range lines {
			payload, ok := dataPayload(line)
			if !ok {
				continue
			}
			if bytes.Equal(payload, []byte("[DONE]")) {
				done = true
				continue
			}
			var chunk openai.ChatChunk
			if json.Unmarshal(payload, &chunk) != nil {
				continue
			}
			for _, c := range chunk.Choices {
				completionBytes += len(c.Delta.Content)
			}
			if chunk.Usage != nil {
				res.Usage = *chunk.Usage
				gotUsage = true
				if !opts.ClientWantsUsage && len(chunk.Choices) == 0 {
					suppress = true
				}
			}
		}
		if done {
			finalize()
		}
		if suppress || writeErr != nil {
			return
		}
		for _, line := range lines {
			if payload, ok := dataPayload(line); ok && hook != nil && !bytes.Equal(payload, []byte("[DONE]")) {
				write([]byte("data: "))
				write(hook.Chunk(payload))
				write([]byte("\n"))
				continue
			}
			write(line)
		}
		write([]byte("\n"))
		if writeErr == nil && flusher != nil {
			flusher.Flush()
		}
	}

	br := bufio.NewReaderSize(x.body, 64<<10)
	var readErr error
	for {
		line, err := br.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			readErr = err // drop the partial line: it may be cut mid-JSON
			break
		}
		if len(line) > 0 {
			if len(bytes.TrimRight(line, "\r\n")) == 0 {
				emit()
			} else {
				if line[len(line)-1] != '\n' {
					line = append(line, '\n')
				}
				event = append(event, line)
			}
		}
		if err != nil { // io.EOF
			break
		}
		if writeErr != nil {
			break
		}
	}
	emit()
	finalize()
	var streamErr *openai.APIError
	if readErr != nil && x.parent.Err() == nil {
		// The upstream failed or went quiet mid-stream. Tell the client in
		// the OpenAI way (an error event) instead of ending as if complete.
		streamErr = interruptedError(x.wd, res.Target)
		write([]byte("data: "))
		write(streamErr.Envelope())
		write([]byte("\n\n"))
	}
	if writeErr == nil && flusher != nil {
		flusher.Flush()
	}

	if !gotUsage {
		res.Usage = estimate(req, completionBytes)
		res.Estimated = true
	}
	if streamErr != nil {
		return res, fmt.Errorf("%w (%v)", streamErr, readErr)
	}
	if readErr != nil {
		return res, fmt.Errorf("upstream stream interrupted: %w", readErr)
	}
	if writeErr != nil {
		return res, fmt.Errorf("client stream write: %w", writeErr)
	}
	return res, nil
}

// dataPayload returns the payload of an SSE `data:` line.
func dataPayload(line []byte) ([]byte, bool) {
	line = bytes.TrimRight(line, "\r\n")
	rest, ok := bytes.CutPrefix(line, []byte("data:"))
	if !ok {
		return nil, false
	}
	return bytes.TrimSpace(rest), true
}

// estimate approximates usage as ceil(bytes/4) when a provider omits it.
func estimate(req *openai.ChatRequest, completionBytes int) openai.Usage {
	promptBytes := 0
	for _, m := range req.Messages {
		promptBytes += len(m.ContentText())
	}
	u := openai.Usage{
		PromptTokens:     ceilDiv(promptBytes, 4),
		CompletionTokens: ceilDiv(completionBytes, 4),
	}
	u.TotalTokens = u.PromptTokens + u.CompletionTokens
	return u
}

func ceilDiv(n, d int) int { return (n + d - 1) / d }

// transportError maps a failed upstream round trip to a client-facing error.
// parent is the client's context.
func transportError(parent context.Context, wd *watchdog, target config.Target, err error) error {
	switch classify(parent, wd, err, OutcomeUnavailable) {
	case OutcomeCanceled:
		return err // client went away; nothing to report to it
	case OutcomeTimeout:
		return openai.NewError(http.StatusGatewayTimeout, openai.TypeUpstream, "upstream_timeout",
			fmt.Sprintf("provider %q timed out", target.Provider))
	}
	return openai.NewError(http.StatusBadGateway, openai.TypeUpstream, "upstream_unavailable",
		fmt.Sprintf("provider %q is unreachable", target.Provider))
}

// interruptedError describes a stream that failed after it started.
func interruptedError(wd *watchdog, target config.Target) *openai.APIError {
	if wd.timedOut() {
		return openai.NewError(http.StatusGatewayTimeout, openai.TypeUpstream, "upstream_timeout",
			fmt.Sprintf("provider %q stopped sending for longer than its timeout", target.Provider))
	}
	return openai.NewError(http.StatusBadGateway, openai.TypeUpstream, "upstream_stream_interrupted",
		fmt.Sprintf("provider %q ended the stream unexpectedly", target.Provider))
}

// watchdog cancels an upstream exchange when the provider goes quiet for
// longer than its timeout: first while waiting for response headers, then
// between body reads. A response that keeps arriving is never cut off.
type watchdog struct {
	timer *time.Timer
	d     time.Duration
	fired atomic.Bool
}

// newWatchdog returns a context cancelled when the watchdog fires (or parent
// ends) and a stop function that must be called when the exchange is over.
func newWatchdog(parent context.Context, d time.Duration) (context.Context, *watchdog, func()) {
	ctx, cancel := context.WithCancel(parent)
	wd := &watchdog{d: d}
	wd.timer = time.AfterFunc(d, func() {
		wd.fired.Store(true)
		cancel()
	})
	return ctx, wd, func() {
		wd.timer.Stop()
		cancel()
	}
}

// kick re-arms the watchdog after progress.
func (wd *watchdog) kick() {
	if !wd.fired.Load() {
		wd.timer.Reset(wd.d)
	}
}

func (wd *watchdog) timedOut() bool { return wd.fired.Load() }

// watchedBody kicks the watchdog whenever upstream bytes arrive.
type watchedBody struct {
	r  io.Reader
	wd *watchdog
}

func (b watchedBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if n > 0 {
		b.wd.kick()
	}
	return n, err
}
