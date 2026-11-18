// Package gateway wires authentication, the request pipeline and the
// upstream router into the HTTP API.
package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/velocebackend/llm_gateway/internal/auth"
	"github.com/velocebackend/llm_gateway/internal/config"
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

	Result    router.Result
	Status    int
	ErrorCode string
	Err       error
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
	observe func(*Call)
	log     *slog.Logger
}

// Option configures a Server.
type Option func(*Server)

// WithStages appends pipeline stages after the built-in ones (PII redaction),
// run in order before the upstream call.
func WithStages(stages ...Stage) Option {
	return func(s *Server) { s.stages = append(s.stages, stages...) }
}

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
		stages: []Stage{RedactPII},
	}
	for _, o := range opts {
		o(s)
	}
	return s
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
	attrs := []any{
		"request_id", c.ID,
		"status", c.Status,
		"latency_ms", time.Since(c.Start).Milliseconds(),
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
	if c.Result.Target.Provider != "" {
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
	if s.observe != nil {
		s.observe(c)
	}
}

func newID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "req_" + hex.EncodeToString(b[:])
}
