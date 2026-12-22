package mcpserve

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/omap"
)

// batching holds the protocol versions whose clients may send several messages
// in one array.
var batching = map[string]bool{"2024-11-05": true, "2025-03-26": true}

const batchRefusal = "A batch is not part of this protocol version; send each message on its own line"

// maxBatchCalls caps the calls in the batches not yet answered. The SDK holds
// every answer of a batch until the last one is there.
const maxBatchCalls = 16

// MaxMessage caps the bytes of one message, and with them everything a client
// can put in a call. It is the longest argument Linux passes to a program.
const MaxMessage = 128 << 10

// lineReader hands the SDK one line at a time. It refuses a message past
// MaxMessage before anything acts on it, and a batch the session's version does
// not have. The SDK would end the connection on such a batch, or run it and leave
// a call unanswered. Each line it hands over is one whole JSON value, since the
// SDK would read a value across lines and so past both checks.
type lineReader struct {
	in     *bufio.Reader
	refuse func(answer []byte)
	open   *openBatches

	opened  bool   // the client sent initialize
	batches bool   // and the version it asked for has batches
	rest    []byte // of the line being read
	err     error  // what follows rest
}

func (r *lineReader) Read(p []byte) (int, error) {
	for len(r.rest) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		r.rest, r.err = r.line()
		var refusal []byte
		if len(r.rest) > MaxMessage {
			refusal, r.rest = refuseLong(r.rest), nil
		} else {
			var err error
			if refusal, err = r.judge(r.rest); err != nil {
				r.err = err
			}
			// The SDK takes nothing but the end of the line after a value.
			r.rest = bytes.TrimSpace(r.rest)
			if refusal != nil || err != nil {
				r.rest = nil
			} else if len(r.rest) > 0 {
				r.rest = append(r.rest, '\n')
			}
		}
		if refusal != nil {
			r.refuse(refusal)
		}
	}
	n := copy(p, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}

// line reads through the next newline, or up to the end of input. It holds a
// line longer than MaxMessage too, since the answer that refuses it needs its ID,
// and gives up at the length the SDK takes.
func (r *lineReader) line() ([]byte, error) {
	var line []byte
	for {
		part, err := r.in.ReadSlice('\n')
		line = append(line, part...)
		if len(line) > mcp.DefaultMaxLineLength {
			return nil, errors.New("a message is longer than 16 MiB")
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, err
		}
	}
}

// judge returns the answer that refuses line, or nil to let the SDK have it. It
// fails on a line that is not one JSON value, which ends the session. Of a key
// given twice it reads the last, as the SDK does.
func (r *lineReader) judge(line []byte) ([]byte, error) {
	if len(bytes.TrimSpace(line)) == 0 {
		return nil, nil
	}
	if err := canon.CheckJSON(line); err != nil {
		return nil, err
	}
	v, err := canon.DecodeOrderedJSON(line)
	if err != nil {
		return nil, err
	}
	if request, ok := v.(*omap.Map); ok && !r.opened && request.Value("method") == "initialize" {
		r.opened = true
		if params, ok := request.Value("params").(*omap.Map); ok {
			version, _ := params.Value("protocolVersion").(string)
			r.batches = batching[version]
		}
	}
	messages, ok := v.([]any)
	if !ok {
		return nil, nil
	}
	var ids []any
	for _, message := range messages {
		call, ok := message.(*omap.Map)
		if !ok || call.Value("id") == nil {
			continue
		}
		if _, asks := call.Get("method"); asks { // a null method is answered too
			ids = append(ids, call.Value("id"))
		}
	}
	problem := batchRefusal
	if r.batches && !slices.ContainsFunc(messages, statesVersion) {
		if r.open.take(len(ids)) {
			return nil, nil
		}
		problem = fmt.Sprintf("Batches hold at most %d calls until they are answered", maxBatchCalls)
	}
	if ids == nil {
		return refuse(nil, problem), nil
	}
	var answers []byte
	for _, id := range ids {
		answers = append(answers, refuse(id, problem)...)
	}
	return answers, nil
}

// openBatches counts the batches the SDK has and has not answered.
type openBatches struct {
	mu             sync.Mutex
	batches, calls int
}

// take lets a batch of n calls in, or reports that it is one too many.
func (o *openBatches) take(n int) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.calls+n > maxBatchCalls {
		return false
	}
	if n > 0 { // the SDK answers no other
		o.batches++
		o.calls += n
	}
	return true
}

// answered forgets the calls once no batch is open. Which one was answered is
// not known here, so until then they all count.
func (o *openBatches) answered() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.batches--; o.batches <= 0 {
		o.batches, o.calls = 0, 0
	}
}

// statesVersion reports whether message names a protocol version of its own, as
// each request from 2026-07-28 on does. That version has no batches, and the
// answer to a batch would wait for a cancelled call that gets none.
func statesVersion(message any) bool {
	request, _ := message.(*omap.Map)
	return request != nil && versionIn(request.Value("params")) >= anyOutputSince
}

// versionIn is the protocol version a request's params name, or "".
func versionIn(params any) string {
	named, _ := params.(*omap.Map)
	if named == nil {
		return ""
	}
	meta, _ := named.Value("_meta").(*omap.Map)
	if meta == nil {
		return ""
	}
	version, _ := meta.Value(mcp.MetaKeyProtocolVersion).(string)
	return version
}

// maxEchoedID caps the ID a refusal of a long message repeats.
const maxEchoedID = 1 << 10

// refuseLong answers a message past MaxMessage, of which it reads the ID alone. A
// notification takes no answer.
// What cannot be read as one message, a batch included, gets one answer with a
// null ID, and so does a message whose ID is long itself.
func refuseLong(line []byte) []byte {
	problem := fmt.Sprintf("A message holds at most %d bytes, and this one has %d", MaxMessage, len(line))
	if canon.CheckJSON(line) != nil { // which also bounds how deep it nests
		return refuse(nil, problem)
	}
	msg, err := jsonrpc.DecodeMessage(line)
	if err != nil {
		return refuse(nil, problem)
	}
	request, ok := msg.(*jsonrpc.Request)
	if !ok || !request.ID.IsValid() {
		return nil
	}
	id := request.ID.Raw()
	if text, ok := id.(string); ok && len(text) > maxEchoedID {
		id = nil
	}
	return refuse(id, problem)
}

func refuse(id any, message string) []byte {
	problem, answer := omap.New(), omap.New()
	problem.Set("code", int64(jsonrpc.CodeInvalidRequest))
	problem.Set("message", message)
	answer.Set("jsonrpc", "2.0")
	answer.Set("id", id)
	answer.Set("error", problem)
	return append([]byte(mustEncode(answer)), '\n')
}

// refusals writes what the server refuses itself, in order and apart from the
// input. The client may not be reading, and the next line may cancel a call. A
// write that fails is not reported here, since a client that is gone closes the
// input too.
type refusals chan func()

// maxRefusals caps the ones not yet written. Past it the input waits.
const maxRefusals = 64

// write runs until done closes.
func (q refusals) write(done <-chan struct{}) {
	for {
		select {
		case next := <-q:
			next()
		case <-done:
			return
		}
	}
}

// flush returns once every refusal queued before it is written.
func (q refusals) flush() {
	written := make(chan struct{})
	q <- func() { close(written) }
	<-written
}

// lineWriter keeps the lines of the SDK and of lineReader apart. A write to a
// pipe nobody reads never returns, so stop gives up on it.
type lineWriter struct {
	out     io.Writer
	open    *openBatches
	turn    chan struct{} // holds a token while a line is written
	stopped chan struct{}
}

func newLineWriter(out io.Writer, open *openBatches) *lineWriter {
	return &lineWriter{out: out, open: open, turn: make(chan struct{}, 1), stopped: make(chan struct{})}
}

func (w *lineWriter) Write(p []byte) (int, error) {
	select {
	case w.turn <- struct{}{}:
	case <-w.stopped:
		return 0, context.Canceled
	}
	// The client may send the next batch once it has the answer to this one, so
	// the room is made before the answer goes out.
	if bytes.HasPrefix(p, []byte("[")) {
		w.open.answered()
	}
	var n int
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		n, err = w.out.Write(p)
		<-w.turn
	}()
	select {
	case <-done:
	case <-w.stopped:
		return 0, context.Canceled
	}
	return n, err
}

// stop fails the write under way and each later one. Call it once.
func (w *lineWriter) stop() { close(w.stopped) }

// Close leaves the stream to its owner.
func (w *lineWriter) Close() error { return nil }
