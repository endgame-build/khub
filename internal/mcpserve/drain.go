package mcpserve

import (
	"context"
	"errors"
	"io"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/endgame-build/khub/internal/canon"
)

// drainTransport holds the end of input back until every call already read has
// its answer. The SDK cancels calls in flight when its reader ends, so without
// this a client that writes its requests and closes the pipe loses the answers.
// It also stops reading while maxWaiting requests are unanswered.
type drainTransport struct{ mcp.Transport }

// Connect opens the wrapped transport's connection.
func (t drainTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	conn, err := t.Transport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &drainConn{Connection: conn, idle: make(chan struct{}, 1), closed: make(chan struct{}),
		pending: map[jsonrpc.ID]*request{}}, nil
}

// maxWaiting caps the requests read and not yet answered. The server holds each
// one, and each answer until it is written.
const maxWaiting = 32

type drainConn struct {
	mcp.Connection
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
}

// Read returns the next message, and the end of input only once no call waits.
func (c *drainConn) Read(ctx context.Context) (jsonrpc.Message, error) {
	if err := c.await(ctx, maxWaiting-1); err != nil {
		return nil, err
	}
	msg, err := c.Connection.Read(ctx)
	if errors.Is(err, io.EOF) {
		if stopped := c.await(ctx, 0); stopped != nil {
			return nil, stopped
		}
		return nil, err
	}
	if req, ok := msg.(*jsonrpc.Request); ok && err == nil && req.ID.IsValid() {
		// The SDK reads the version from each request, whatever opened the
		// session. Params that do not parse name none.
		params, _ := canon.DecodeOrderedJSON(req.Params)
		c.mu.Lock()
		c.pending[req.ID] = &request{droppable: versionIn(params) >= anyOutputSince}
		c.mu.Unlock()
	}
	return msg, err
}

// await returns once at most n requests wait for their answers, or with the
// reason to stop reading.
func (c *drainConn) await(ctx context.Context, n int) error {
	for c.waiting() > n {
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
		return nil
	}
	return c.Connection.Write(ctx, msg)
}

// DropResponse tells the connection that the client cancelled a call. From
// 2026-07-28 on the protocol says not to answer it, and earlier it is answered.
func (c *drainConn) DropResponse(id jsonrpc.ID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r := c.pending[id]; r != nil && r.droppable {
		r.dropped = true
	}
}

// Close closes the connection and releases a Read that waits for answers.
func (c *drainConn) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return c.Connection.Close()
}

func (c *drainConn) waiting() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending) + c.writing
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
