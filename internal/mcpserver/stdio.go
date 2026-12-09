package mcpserver

import (
	"bytes"
	"encoding/json"
	"io"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
)

// The SDK rejects some calls (unknown methods, malformed params, etc.) before
// receiving middleware. Observe only error codes on its newline-framed output.
// IOTransport retains the SDK's stdio batching, negotiation and cancellation.
type stdioOutput struct {
	io.Writer
	server *Server
}

func (stdioOutput) Close() error { return nil } // stdout belongs to the process

func (w stdioOutput) Write(frame []byte) (int, error) {
	n, err := w.Writer.Write(frame)
	if !bytes.Contains(frame, []byte(`"error":`)) {
		return n, err
	}
	type envelope struct {
		ID    any `json:"id"`
		Error *struct {
			Code int64 `json:"code"`
		} `json:"error"`
	}
	var replies []envelope
	dec := json.NewDecoder(bytes.NewReader(frame))
	dec.UseNumber()
	if frame[0] == '[' {
		if dec.Decode(&replies) != nil {
			return n, err
		}
	} else {
		var reply envelope
		if dec.Decode(&reply) != nil {
			return n, err
		}
		replies = []envelope{reply}
	}
	for _, reply := range replies {
		if reply.Error == nil {
			continue
		}
		id, _ := jsonrpc.MakeID(reply.ID)
		if _, logged := w.server.stdioErrors.LoadAndDelete(id); !logged {
			w.server.log.Warn("mcp.rpc", "transport", "stdio", "request_id", w.server.nextID.Add(1), "result", "failed", "rpc_code", reply.Error.Code)
		}
	}
	return n, err
}
