package mcpserve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/omap"
)

// drainTransport holds the end of input back until every call already read has
// its answer. The SDK cancels calls in flight when its reader ends, so without
// this a client that writes its requests and closes the pipe loses the answers.
// It also refuses a request while maxWaiting others are unanswered, and drops a
// notification that changes nothing.
type drainTransport struct {
	mcp.Transport
	refused refusals
	out     *answerWriter
}

// Connect opens the wrapped transport's connection.
func (t drainTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	conn, err := t.Transport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &drainConn{Connection: conn, refused: t.refused, out: t.out, idle: make(chan struct{}, 1), closed: make(chan struct{}),
		pending: map[jsonrpc.ID]*request{}}, nil
}

// maxWaiting caps the requests read and not yet answered. The server holds each
// one, and each answer until it is written.
const maxWaiting = 64

// codeBusy is JSON-RPC's first code for a server's own errors.
const codeBusy = -32000

type drainConn struct {
	mcp.Connection
	refused   refusals
	out       *answerWriter
	closeOnce sync.Once
	closed    chan struct{}

	// idle holds a token whenever an answer may have been the last one.
	idle chan struct{}

	mu      sync.Mutex
	pending map[jsonrpc.ID]*request
	writing int // answers taken off pending and not yet written
}

// request is one the server has read and not yet answered.
type request struct {
	droppable bool // once cancelled it gets no answer
	dropped   bool
	cancelled bool
}

// Read returns the next message, and the end of input only once no call waits.
// It refuses a request past maxWaiting and reads on, since the next message may
// cancel a call that waits.
func (c *drainConn) Read(ctx context.Context) (jsonrpc.Message, error) {
	for {
		msg, err := c.Connection.Read(ctx)
		if err != nil {
			c.refused.flush()
		}
		if errors.Is(err, io.EOF) {
			if stopped := c.await(ctx); stopped != nil {
				return nil, stopped
			}
			return nil, err
		}
		req, ok := msg.(*jsonrpc.Request)
		if err != nil || !ok {
			return msg, err
		}
		if !req.ID.IsValid() {
			if c.cancels(req) {
				return msg, nil
			}
			continue
		}
		if !c.full() {
			// The SDK reads the version from each request, whatever opened the
			// session. Params that do not parse name none.
			params, _ := canon.DecodeOrderedJSON(req.Params)
			c.mu.Lock()
			c.pending[req.ID] = &request{droppable: versionIn(params) >= anyOutputSince}
			c.mu.Unlock()
			return msg, nil
		}
		busy := &jsonrpc.Error{Code: codeBusy, Message: fmt.Sprintf("%d requests are unanswered; send this one again after an answer", maxWaiting)}
		c.refused <- func() {
			_ = c.send(ctx, &jsonrpc.Response{ID: req.ID, Error: busy})
		}
	}
}

// cancels reports whether a notification names a request that waits and is not yet
// cancelled. No other changes anything here, and the SDK queues each one without a
// limit while its answer to initialize waits for the client to read.
func (c *drainConn) cancels(note *jsonrpc.Request) bool {
	if note.Method != "notifications/cancelled" {
		return false
	}
	params, _ := canon.DecodeOrderedJSON(note.Params)
	named, _ := params.(*omap.Map)
	if named == nil {
		return false
	}
	of := idKey(named.Value("requestId"))
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, r := range c.pending {
		if id.Raw() == of {
			return !r.cancelled
		}
	}
	return false
}

// full reports whether maxWaiting requests are unanswered. The client can have an
// answer just before its write returns here, so full gives a write that moment.
func (c *drainConn) full() bool {
	for moment := time.After(10 * time.Millisecond); ; {
		c.mu.Lock()
		full, writing := len(c.pending)+c.writing >= maxWaiting, c.writing > 0
		c.mu.Unlock()
		if !full || !writing {
			return full
		}
		select {
		case <-c.idle:
		case <-moment:
			return true
		}
	}
}

// await returns once every request has its answer, or with the reason not to wait.
func (c *drainConn) await(ctx context.Context) error {
	for c.waiting() {
		select {
		case <-c.idle:
		case <-c.closed:
			return io.EOF
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// Write sends a message, unless it answers a call the client cancelled.
func (c *drainConn) Write(ctx context.Context, msg jsonrpc.Message) error {
	res, ok := msg.(*jsonrpc.Response)
	if !ok {
		return c.Connection.Write(ctx, msg)
	}
	// The client may use the ID again once it has the answer, so the call is
	// forgotten before the answer goes out.
	c.mu.Lock()
	r := c.pending[res.ID]
	delete(c.pending, res.ID)
	c.writing++
	c.mu.Unlock()
	defer c.written()
	if r != nil && r.dropped {
		c.out.drop(res.ID)
		return nil
	}
	return c.send(ctx, res)
}

func (c *drainConn) send(ctx context.Context, res *jsonrpc.Response) error {
	return c.out.send(ctx, res.ID, func() error { return c.Connection.Write(ctx, res) })
}

// DropResponse tells the connection that the client cancelled a call. From
// 2026-07-28 on the protocol says not to answer it, and earlier it is answered.
func (c *drainConn) DropResponse(id jsonrpc.ID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r := c.pending[id]; r != nil {
		r.cancelled, r.dropped = true, r.droppable
	}
}

// Close closes the connection and releases a Read that waits for answers.
func (c *drainConn) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return c.Connection.Close()
}

func (c *drainConn) waiting() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending)+c.writing > 0
}

func (c *drainConn) written() {
	c.mu.Lock()
	c.writing--
	c.mu.Unlock()
	select {
	case c.idle <- struct{}{}:
	default:
	}
}
