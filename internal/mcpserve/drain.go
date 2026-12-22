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
type drainTransport struct{ mcp.Transport }

// Connect opens the wrapped transport's connection.
func (t drainTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	conn, err := t.Transport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &drainConn{Connection: conn, idle: make(chan struct{}, 1), closed: make(chan struct{}),
		pending: map[jsonrpc.ID]bool{}, dropped: map[jsonrpc.ID]bool{}}, nil
}

// subscriptionsListen is the one request the server never answers while the
// connection lasts, so the end of input does not wait for it.
const subscriptionsListen = "subscriptions/listen"

type drainConn struct {
	mcp.Connection
	closeOnce sync.Once
	closed    chan struct{}

	// idle holds a token whenever an answer may have been the last one.
	idle chan struct{}

	mu      sync.Mutex
	pending map[jsonrpc.ID]bool // true when a cancelled call gets no answer
	writing int                 // answers taken off pending and not yet written
	dropped map[jsonrpc.ID]bool
}

// Read returns the next message, and the end of input only once no call waits.
func (c *drainConn) Read(ctx context.Context) (jsonrpc.Message, error) {
	msg, err := c.Connection.Read(ctx)
	if errors.Is(err, io.EOF) {
		for c.waiting() {
			select {
			case <-c.idle:
			case <-c.closed:
				return nil, err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return nil, err
	}
	if req, ok := msg.(*jsonrpc.Request); ok && err == nil && req.ID.IsValid() && req.Method != subscriptionsListen {
		// The SDK reads the version from each request, whatever opened the
		// session. Params that do not parse name none.
		params, _ := canon.DecodeOrderedJSON(req.Params)
		c.mu.Lock()
		c.pending[req.ID] = versionIn(params) >= anyOutputSince
		c.mu.Unlock()
	}
	return msg, err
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
	dropped := c.dropped[res.ID]
	delete(c.pending, res.ID)
	delete(c.dropped, res.ID)
	c.writing++
	c.mu.Unlock()
	defer c.written()
	if dropped {
		return nil
	}
	return c.Connection.Write(ctx, msg)
}

// DropResponse tells the connection that the client cancelled a call. From
// 2026-07-28 on the protocol says not to answer it, and earlier it is answered.
func (c *drainConn) DropResponse(id jsonrpc.ID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending[id] {
		c.dropped[id] = true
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
	return len(c.pending) > 0 || c.writing > 0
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
