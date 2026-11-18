// Package gateway wires authentication, the request pipeline and the
// upstream router into the HTTP API.
package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/velocebackend/llm_gateway/internal/auth"
	"github.com/velocebackend/llm_gateway/internal/budget"
	"github.com/velocebackend/llm_gateway/internal/config"
	"github.com/velocebackend/llm_gateway/internal/ledger"
	"github.com/velocebackend/llm_gateway/internal/openai"
	"github.com/velocebackend/llm_gateway/internal/pii"
	"github.com/velocebackend/llm_gateway/internal/router"
)

// statusClientClosed is logged when the client disconnects before a response.
const statusClientClosed = 499

// Call carries one chat completion request through the pipeline.
// Later stages (budget, PII, cache, ledger) read and annotate it.
type Call struct {
	ID    string
	Start time.Time
	Ctx   context.Context
	W     http.ResponseWriter

	Key              *config.VirtualKey
	Alias            string
	Req              *openai.ChatRequest
	Route            config.Route
	ClientWantsUsage bool

	// Redactions counts PII replacements per kind (never the values).
	Redactions map[pii.Kind]int
	// RedactionTotal is the sum of Redactions.
	RedactionTotal int
	// Hooks transform the upstream response (e.g. PII restore).
	Hooks router.Hooks
	// CacheStatus is HIT, MISS or BYPASS (empty means BYPASS); SavedUSD is
	// the upstream cost a cache hit avoided.
	CacheStatus string
	SavedUSD    float64

	Result    router.Result
	Status    int
	ErrorCode string
	Err       error
	// Latency is set when the call finishes.
	Latency time.Duration
}

// Next continues the pipeline.
type Next func(*Call) error

// Stage is one pipeline step. It may act before and/or after calling next,
// or short-circuit by returning without calling it.
type Stage func(c *Call, next Next) error

// Server is the gateway HTTP API.
type Server struct {
	cfg     *config.Config
	keys    *auth.Keys
	router  *router.Router
	stages  []Stage
	extra   []Stage
	budget  *budget.Guard
	ledger  Recorder
	observe func(*Call)
	log     *slog.Logger
	// inflight counts chat requests that have not finished (ledger entry
	// recorded); Drain waits for it to reach zero.
	inflight atomic.Int64
}

// Recorder stores ledger entries; *ledger.Writer implements it.
type Recorder interface {
	Record(ledger.Entry)
}

// Option configures a Server.
type Option func(*Server)

// WithStages appends pipeline stages after the built-in ones (budget guard,
// PII redaction), run in order before the upstream call.
func WithStages(stages ...Stage) Option {
	return func(s *Server) { s.extra = append(s.extra, stages...) }
}

// WithBudget enforces the keys' spend caps with g and adds each request's
// cost to it.
func WithBudget(g *budget.Guard) Option { return func(s *Server) { s.budget = g } }

// WithLedger records one entry per chat request.
func WithLedger(r Recorder) Option { return func(s *Server) { s.ledger = r } }

// WithObserver registers a callback invoked after every chat request completes.
func WithObserver(fn func(*Call)) Option { return func(s *Server) { s.observe = fn } }

// WithLogger sets the logger (default slog.Default()).
func WithLogger(l *slog.Logger) Option { return func(s *Server) { s.log = l } }

// New builds a Server from a validated config.
func New(cfg *config.Config, opts ...Option) *Server {
	s := &Server{
		cfg:    cfg,
		keys:   auth.NewKeys(cfg.VirtualKeys),
		router: router.New(cfg),
		log:    slog.Default(),
	}
	for _, o := range opts {
		o(s)
	}
	if s.budget != nil {
		s.stages = append(s.stages, s.checkBudget)
	}
	s.stages = append(s.stages, RedactPII)
	s.stages = append(s.stages, s.extra...)
	return s
}

// checkBudget rejects the request with 402 when the key's daily or monthly
// spend cap is used up, before anything else (PII, cache, upstream) runs.
func (s *Server) checkBudget(c *Call, next Next) error {
	ex, over := s.budget.Check(c.Key)
	if !over {
		return next(c)
	}
	c.W.Header().Set("X-Gateway-Budget-Reset", ex.Reset.Format(time.RFC3339))
	return openai.NewError(http.StatusPaymentRequired, openai.TypeInsufficientQuota, "budget_exceeded",
		fmt.Sprintf("%s budget of $%.2f for key '%s' is used up ($%.6f spent); it resets at %s",
			ex.Window, ex.LimitUSD, c.Key.Name, ex.SpentUSD, ex.Reset.Format(time.RFC3339)))
}

// Drain waits until every chat request in progress has finished and recorded
// its ledger entry, or ctx ends. Call it after the HTTP server has stopped
// accepting requests.
func (s *Server) Drain(ctx context.Context) error {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for s.inflight.Load() > 0 {
		select {
		case <-ctx.Done():
			return fmt.Errorf("%d requests still running: %w", s.inflight.Load(), ctx.Err())
		case <-tick.C:
		}
	}
	return nil
}

// Handler returns the gateway's HTTP routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", s.handleChat)
	mux.HandleFunc("/v1/", s.handleUnknownV1)
	mux.HandleFunc("GET /healthz", handleHealth)
	return mux
}

func handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

func (s *Server) handleUnknownV1(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Gateway-Request-Id", newID())
	if _, ok := s.authenticate(r); !ok {
		openai.WriteError(w, http.StatusUnauthorized, openai.TypeAuthentication, "invalid_api_key", "invalid or missing virtual API key")
		return
	}
	openai.WriteError(w, http.StatusNotFound, openai.TypeNotFound, "unknown_endpoint", "endpoint "+r.URL.Path+" is not supported by the gateway")
}

func (s *Server) authenticate(r *http.Request) (*config.VirtualKey, bool) {
	token, ok := auth.BearerToken(r)
	if !ok {
		return nil, false
	}
	return s.keys.Lookup(token)
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	s.inflight.Add(1)
	defer s.inflight.Add(-1) // runs after finish
	c := &Call{ID: newID(), Start: time.Now(), Ctx: r.Context(), W: w}
	w.Header().Set("X-Gateway-Request-Id", c.ID)
	defer s.finish(c)

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		s.fail(c, openai.NewError(http.StatusMethodNotAllowed, openai.TypeInvalidRequest, "method_not_allowed", "use POST"))
		return
	}

	key, ok := s.authenticate(r)
	if !ok {
		s.fail(c, openai.NewError(http.StatusUnauthorized, openai.TypeAuthentication, "invalid_api_key", "invalid or missing virtual API key"))
		return
	}
	c.Key = key

	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.cfg.Server.MaxBodyBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			s.fail(c, openai.NewError(http.StatusRequestEntityTooLarge, openai.TypeInvalidRequest, "request_too_large", "request body exceeds the gateway limit"))
			return
		}
		s.fail(c, openai.NewError(http.StatusBadRequest, openai.TypeInvalidRequest, "invalid_body", "could not read request body"))
		return
	}

	var req openai.ChatRequest
	if err := json.Unmarshal(data, &req); err != nil {
		s.fail(c, openai.NewError(http.StatusBadRequest, openai.TypeInvalidRequest, "invalid_json", "request body is not valid JSON: "+err.Error()))
		return
	}
	if err := req.Validate(); err != nil {
		s.fail(c, openai.NewError(http.StatusBadRequest, openai.TypeInvalidRequest, "invalid_request", err.Error()))
		return
	}
	c.Req = &req
	c.Alias = req.Model
	c.ClientWantsUsage = req.StreamOptions != nil && req.StreamOptions.IncludeUsage

	route, ok := s.router.Route(req.Model)
	if !ok {
		s.fail(c, openai.NewError(http.StatusNotFound, openai.TypeNotFound, "model_not_found", "model '"+req.Model+"' does not exist"))
		return
	}
	if !key.Allows(req.Model) {
		s.fail(c, openai.NewError(http.StatusForbidden, openai.TypePermission, "model_not_allowed", "this key is not allowed to use model '"+req.Model+"'"))
		return
	}
	c.Route = route

	if err := s.run(c); err != nil {
		c.Err = err
		var apiErr *openai.APIError
		switch {
		case c.Result.Committed:
			// Response already started; nothing more can be sent.
		case errors.As(err, &apiErr):
			s.fail(c, apiErr)
		case r.Context().Err() != nil:
			c.Status = statusClientClosed
		default:
			s.fail(c, openai.NewError(http.StatusInternalServerError, openai.TypeServer, "internal_error", "internal gateway error"))
		}
	}
}

// run executes the stages followed by the upstream forward.
func (s *Server) run(c *Call) error {
	var step func(i int) Next
	step = func(i int) Next {
		if i == len(s.stages) {
			return s.forward
		}
		return func(c *Call) error { return s.stages[i](c, step(i+1)) }
	}
	return step(0)(c)
}

// forward is the terminal stage: send to the route's targets in order,
// failing over between them.
func (s *Server) forward(c *Call) error {
	res, err := s.router.Forward(c.Ctx, c.W, c.Req, c.Route.Targets(), router.Options{
		ClientWantsUsage: c.ClientWantsUsage,
		Hooks:            c.Hooks,
		OnFailover: func(failed router.Attempt, next config.Target) {
			s.log.Warn("provider failover",
				"request_id", c.ID,
				"alias", c.Alias,
				"from_provider", failed.Target.Provider,
				"from_model", failed.Target.Model,
				"reason", failed.Outcome,
				"upstream_status", failed.Status,
				"to_provider", next.Provider,
				"to_model", next.Model,
				"may_be_billed", failed.MayBeBilled(),
			)
		},
	})
	c.Result = res
	if res.Committed {
		c.Status = res.Status
	}
	return err
}

func (s *Server) fail(c *Call, e *openai.APIError) {
	c.Status = e.Status
	c.ErrorCode = e.Code
	e.Write(c.W)
}

func (s *Server) finish(c *Call) {
	c.Latency = time.Since(c.Start)
	attrs := []any{
		"request_id", c.ID,
		"status", c.Status,
		"latency_ms", c.Latency.Milliseconds(),
	}
	if c.Key != nil {
		attrs = append(attrs, "key", c.Key.Name)
	}
	if c.Alias != "" {
		attrs = append(attrs, "alias", c.Alias)
	}
	if c.Req != nil {
		attrs = append(attrs, "stream", c.Req.Stream)
	}
	if c.Result.Committed {
		attrs = append(attrs,
			"provider", c.Result.Target.Provider,
			"upstream_model", c.Result.Target.Model,
			"prompt_tokens", c.Result.Usage.PromptTokens,
			"completion_tokens", c.Result.Usage.CompletionTokens,
			"usage_estimated", c.Result.Estimated,
			"cost_usd", c.Result.CostUSD(),
		)
	}
	if n := len(c.Result.Attempts); n > 0 {
		attrs = append(attrs, "attempts", n)
	}
	if n := c.RedactionTotal; n > 0 {
		attrs = append(attrs, "redactions", n)
	}
	if c.ErrorCode != "" {
		attrs = append(attrs, "error_code", c.ErrorCode)
	}
	if c.Err != nil {
		attrs = append(attrs, "error", c.Err.Error())
		s.log.Warn("chat completion", attrs...)
	} else {
		s.log.Info("chat completion", attrs...)
	}
	if s.ledger != nil || s.budget != nil {
		e := c.LedgerEntry()
		if s.budget != nil && c.Key != nil {
			s.budget.Add(c.Key.Name, e.CostUSD, c.Start)
		}
		if s.ledger != nil {
			s.ledger.Record(e)
		}
	}
	if s.observe != nil {
		s.observe(c)
	}
}

// LedgerEntry summarises the finished call as a ledger row. Provider, tokens
// and cost are filled only when a provider's response reached the client
// (Result.Committed); a request no provider served costs nothing here.
func (c *Call) LedgerEntry() ledger.Entry {
	e := ledger.Entry{
		Time:        c.Start,
		RequestID:   c.ID,
		Alias:       c.Alias,
		Status:      c.Status,
		CacheStatus: c.CacheStatus,
		SavedUSD:    c.SavedUSD,
		Latency:     c.Latency,
		Redactions:  c.RedactionTotal,
		Attempts:    len(c.Result.Attempts),
		ErrorCode:   c.ErrorCode,
	}
	if c.Key != nil {
		e.KeyName = c.Key.Name
	}
	if c.Req != nil {
		e.Stream = c.Req.Stream
	}
	if res := c.Result; res.Committed {
		e.Provider = res.Target.Provider
		e.UpstreamModel = res.Target.Model
		e.PromptTokens = res.Usage.PromptTokens
		e.CompletionTokens = res.Usage.CompletionTokens
		e.Estimated = res.Estimated
		e.CostUSD = res.CostUSD()
	}
	if len(c.Result.Attempts) > 1 {
		e.FailoverFrom = c.Result.Attempts[0].Target.Provider
	}
	if e.ErrorCode == "" {
		var apiErr *openai.APIError
		if errors.As(c.Err, &apiErr) {
			e.ErrorCode = apiErr.Code
		}
	}
	return e
}

func newID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "req_" + hex.EncodeToString(b[:])
}
