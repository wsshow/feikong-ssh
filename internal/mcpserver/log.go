package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"sync/atomic"
	"time"

	"feikong-ssh/internal/policy"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type callLogKey struct{}
type httpLogKey struct{}
type httpLog struct {
	peer       string
	call       bool // set synchronously while decoding the POST
	dispatched atomic.Bool
}

// A decoded call can receive a JSON-RPC rejection with HTTP 200 before the
// SDK has dispatched it to receiving middleware.
func observeHTTPCall(ctx context.Context, msg mcp.StreamableHTTPRequestSummary) {
	if h, ok := ctx.Value(httpLogKey{}).(*httpLog); ok {
		h.call = msg.RequestID.IsValid() && !msg.IsResponse
	}
}

// Only typed tool handlers can supply these fields. Arguments and results may
// contain credentials and must never be passed to the request logger.
type callLog struct {
	host      string
	errorCode string
	exitCode  *int
}

func (s *Server) logRequests(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		start := time.Now()
		transport := "stdio"
		httpReq, _ := ctx.Value(httpLogKey{}).(*httpLog)
		if httpReq != nil {
			transport = "http"
			httpReq.dispatched.Store(true)
		}
		attrs := []slog.Attr{slog.String("transport", transport), slog.Uint64("request_id", s.nextID.Add(1)), slog.String("method", method)}
		if httpReq != nil && httpReq.peer != "" {
			attrs = append(attrs, slog.String("peer", httpReq.peer))
		}
		tool := ""
		if call, ok := req.(*mcp.CallToolRequest); ok && call.Params != nil {
			tool = call.Params.Name
			if !s.tools[tool] {
				tool = "unknown"
			}
			attrs = append(attrs, slog.String("tool", tool))
		}
		if s.verbose {
			s.log.LogAttrs(ctx, slog.LevelInfo, "mcp.request.start", attrs...)
		}
		var event callLog
		res, err := next(context.WithValue(ctx, callLogKey{}, &event), method, req)
		if err != nil && httpReq == nil && req.GetID().IsValid() {
			id := req.GetID()
			s.stdioErrors.Store(id, &event)
			context.AfterFunc(ctx, func() { s.stdioErrors.CompareAndDelete(id, &event) })
		}
		s.logResult(ctx, attrs, method, tool, start, event, res, err)
		return res, err
	}
}

func (s *Server) logResult(ctx context.Context, attrs []slog.Attr, method, tool string, start time.Time, event callLog, res mcp.Result, err error) {
	if err != nil {
		var rpcErr *jsonrpc.Error
		if errors.As(err, &rpcErr) {
			event.errorCode = "rpc_error"
			attrs = append(attrs, slog.Int64("rpc_code", rpcErr.Code))
		} else {
			event.errorCode = policy.Code(err)
		}
	}
	if r, ok := res.(*mcp.CallToolResult); ok && r != nil && r.IsError && event.errorCode == "" {
		// The SDK rejects invalid arguments before entering our typed handler.
		event.errorCode = "invalid_arguments"
	}
	failed := event.errorCode != "" || (event.exitCode != nil && *event.exitCode != 0)
	poll := method == "ping" || tool == "ssh_shell_read" || tool == "ssh_job_output" || tool == "ssh_job_status"
	if poll && !failed && !s.verbose {
		return
	}
	if event.host != "" {
		attrs = append(attrs, slog.String("host", event.host))
	}
	if event.exitCode != nil {
		attrs = append(attrs, slog.Int("exit_code", *event.exitCode))
	}
	if event.errorCode != "" {
		attrs = append(attrs, slog.String("error_code", event.errorCode))
	}
	level, result := slog.LevelInfo, "ok"
	if failed {
		level, result = slog.LevelWarn, "failed"
	}
	attrs = append(attrs, slog.String("result", result), slog.Int64("duration_ms", time.Since(start).Milliseconds()))
	s.log.LogAttrs(ctx, level, "mcp.request", attrs...)
}

// Unwrap preserves ResponseController support for streaming responses.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *statusWriter) WriteHeader(status int) {
	if status >= 200 && w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(data)
}

func (w *statusWriter) FlushError() error {
	err := http.NewResponseController(w.ResponseWriter).Flush()
	if err == nil && w.status == 0 {
		w.status = http.StatusOK
	}
	return err
}

func (s *Server) logHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		peer := ""
		if addr, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
			peer = addr.Addr().WithZone("").String()
		}
		h := &httpLog{peer: peer}
		ctx := context.WithValue(r.Context(), httpLogKey{}, h)
		rec := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(rec, r.WithContext(ctx))
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		if status >= 400 || (h.call && !h.dispatched.Load()) {
			code := "http_rejected"
			if status < 400 {
				code = "rpc_rejected"
			} else if status == http.StatusUnauthorized {
				code = "bearer_required"
			}
			s.log.WarnContext(ctx, "mcp.http", "transport", "http", "request_id", s.nextID.Add(1), "peer", peer, "status", status, "result", "failed", "error_code", code, "duration_ms", time.Since(start).Milliseconds())
		}
	})
}
