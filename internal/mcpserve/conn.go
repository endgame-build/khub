package mcpserve

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/omap"
)

// conn is one session on a pair of streams, with one JSON-RPC message per line. The
// SDK's own connection ends the session on a line it cannot use, and cancels the calls
// in flight when the input ends. This one answers such a line and reads on, and it
// holds the end of input back until every call has its answer.
type conn struct {
	out    io.Writer
	turn   chan struct{}   // holds a token while a line is written
	giveUp <-chan struct{} // closed when no write may hold the server up any longer

	lines   chan []byte // closed at the end of input
	readErr error       // why it ended, set before lines closes

	closeOnce sync.Once
	closed    chan struct{}

	mu       sync.Mutex
	waiting  map[jsonrpc.ID]*request
	answered chan struct{} // holds a token when a request left waiting
}

// request is one the server has read and not yet answered.
type request struct {
	droppable bool // once cancelled it gets no answer
	dropped   bool
}

func newConn(in io.Reader, out io.Writer, giveUp <-chan struct{}) *conn {
	c := &conn{
		out: out, turn: make(chan struct{}, 1), giveUp: giveUp,
		lines: make(chan []byte), closed: make(chan struct{}),
		waiting: map[jsonrpc.ID]*request{}, answered: make(chan struct{}, 1),
	}
	go c.readLines(bufio.NewReader(in))
	return c
}

// Connect makes conn its own transport.
func (c *conn) Connect(context.Context) (mcp.Connection, error) { return c, nil }

// SessionID is empty, since the pipe is the session.
func (c *conn) SessionID() string { return "" }

// readLines runs apart from Read, because a read of stdin does not stop when the
// server does.
func (c *conn) readLines(in *bufio.Reader) {
	for c.readErr == nil {
		var line []byte
		line, c.readErr = in.ReadBytes('\n')
		select {
		case c.lines <- bytes.TrimSpace(line):
		case <-c.closed:
			return
		}
	}
	close(c.lines)
}

// Read returns the next message, and the end of input only once no request waits.
func (c *conn) Read(context.Context) (jsonrpc.Message, error) {
	for {
		select {
		case line, more := <-c.lines:
			if !more {
				c.drain()
				return nil, c.readErr
			}
			if len(line) == 0 {
				continue
			}
			msg, refusal := c.accept(line)
			if refusal == nil {
				return msg, nil
			}
			if err := c.send(refusal); err != nil {
				return nil, err
			}
		case <-c.closed:
			return nil, io.EOF
		}
	}
}

// accept reads a line as a message, or returns the answer that refuses it.
func (c *conn) accept(line []byte) (jsonrpc.Message, []byte) {
	if !canon.ValidJSON(line) {
		return nil, refuse(nil, jsonrpc.CodeParseError, "A line holds one whole message, and this one is not one JSON value")
	}
	if line[0] == '[' {
		return nil, refuse(nil, jsonrpc.CodeInvalidRequest, "khub takes no batch; send each message on its own line")
	}
	msg, err := jsonrpc.DecodeMessage(line)
	if err != nil {
		return nil, refuse(idIn(line), jsonrpc.CodeInvalidRequest, "This is no JSON-RPC 2.0 message, or it nests more than 1,000 levels deep")
	}
	req, ok := msg.(*jsonrpc.Request)
	if !ok || !req.ID.IsValid() {
		return msg, nil
	}
	r := &request{droppable: versionIn(req.Params) >= anyOutputSince}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.waiting[req.ID] != nil {
		// The SDK would leave it without an answer.
		return nil, refuse(nil, jsonrpc.CodeInvalidRequest, "A request has the ID of another that waits for its answer")
	}
	c.waiting[req.ID] = r
	return msg, nil
}

// idIn is the ID in a line that is no message, or nil.
func idIn(line []byte) any {
	v, _ := canon.DecodeOrderedJSONStrict(line)
	if fields, ok := v.(*omap.Map); ok {
		switch id := fields.Value("id").(type) {
		case string, int64:
			return id
		}
	}
	return nil
}

// versionIn is the protocol version a request's params name, or "". The SDK reads it
// from each request, whatever opened the session.
func versionIn(params []byte) string {
	v, _ := canon.DecodeOrderedJSONStrict(params)
	named, ok := v.(*omap.Map)
	if !ok {
		return ""
	}
	meta, ok := named.Value("_meta").(*omap.Map)
	if !ok {
		return ""
	}
	version, _ := meta.Value(mcp.MetaKeyProtocolVersion).(string)
	return version
}

func refuse(id any, code int64, message string) []byte {
	problem, answer := omap.New(), omap.New()
	problem.Set("code", code)
	problem.Set("message", message)
	answer.Set("jsonrpc", "2.0")
	answer.Set("id", id)
	answer.Set("error", problem)
	return []byte(mustEncode(answer))
}

// drain returns once every request has its answer, or the connection is closed.
func (c *conn) drain() {
	for {
		c.mu.Lock()
		left := len(c.waiting)
		c.mu.Unlock()
		if left == 0 {
			return
		}
		select {
		case <-c.answered:
		case <-c.closed:
			return
		}
	}
}

// Write sends a message, unless it answers a request the client cancelled.
func (c *conn) Write(_ context.Context, msg jsonrpc.Message) error {
	if res, ok := msg.(*jsonrpc.Response); ok && c.finish(res.ID).dropped {
		return nil
	}
	line, err := jsonrpc.EncodeMessage(msg)
	if err != nil {
		return err
	}
	return c.send(line)
}

// finish forgets a request before its answer goes out, since the client may use the
// ID again once it has the answer.
func (c *conn) finish(id jsonrpc.ID) request {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.waiting[id]
	if r == nil {
		return request{}
	}
	delete(c.waiting, id)
	select {
	case c.answered <- struct{}{}:
	default:
	}
	return *r
}

// send writes one line. A write to a pipe nobody reads never returns, so it stops
// waiting for one at giveUp.
func (c *conn) send(line []byte) error {
	select {
	case c.turn <- struct{}{}:
	case <-c.giveUp:
		return context.Canceled
	}
	done := make(chan error, 1)
	go func() {
		_, err := c.out.Write(append(line, '\n'))
		<-c.turn
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-c.giveUp:
		return context.Canceled
	}
}

// DropResponse tells the connection that the client cancelled a request. From
// 2026-07-28 on the protocol says not to answer it, and earlier it is answered.
func (c *conn) DropResponse(id jsonrpc.ID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r := c.waiting[id]; r != nil {
		r.dropped = r.droppable
	}
}

// Close releases Read. The streams stay with their owner.
func (c *conn) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}
