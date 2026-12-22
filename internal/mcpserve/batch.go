package mcpserve

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"strconv"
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

// maxNesting caps how deep one message nests. The SDK ends the session past 1,000.
const maxNesting = 500

// lineReader hands the SDK one line at a time. It refuses a message past
// MaxMessage before anything acts on it, a batch the session's version does not
// have, and a message the SDK cannot read. The SDK would end the connection on
// one, or run it and leave a call unanswered. Each line it hands over is one whole
// JSON value, since the SDK would read a value across lines and so past the checks.
type lineReader struct {
	in     *bufio.Reader
	refuse func(refusal []byte, ids *answer)
	ids    *waitingIDs

	opened  bool   // the client sent initialize
	batches bool   // and only ever for a version that has batches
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
		var ids *answer // in use until the refusal is written
		if len(r.rest) > MaxMessage {
			refusal, ids = r.refuseLong(r.rest)
			r.rest = nil
		} else if r.rest = bytes.TrimSpace(r.rest); len(r.rest) > 0 {
			var pass bool
			var err error
			if refusal, ids, pass, err = r.judge(r.rest); err != nil {
				r.err = err
			}
			if pass {
				r.rest = append(r.rest, '\n') // the SDK takes nothing else after a value
			} else {
				r.rest = nil
			}
		}
		if refusal != nil {
			r.refuse(refusal, ids)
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

// judge says whether the SDK may have line, and if not, what answers it. It fails
// on a line that is not one JSON value, which ends the session.
func (r *lineReader) judge(line []byte) (refusal []byte, ids *answer, pass bool, err error) {
	deep := nesting(line) > maxNesting
	if err := canon.CheckJSON(line); err != nil {
		if deep { // the decoder has a limit of its own
			return refuse(nil, nestingRefusal), nil, false, nil
		}
		return nil, nil, false, err
	}
	batch, raws := line[0] == '[', [][]byte{line}
	if batch {
		if raws, err = canon.JSONItems(line); err != nil {
			return nil, nil, false, err
		}
	}
	messages := make([]message, len(raws))
	var waits []jsonrpc.ID
	problem := ""
	modern := false
	for i, raw := range raws {
		messages[i] = readMessage(raw)
		if m := messages[i]; m.request != nil && m.request.ID.IsValid() {
			waits = append(waits, m.request.ID)
		}
		modern = modern || messages[i].version >= anyOutputSince
		if problem == "" {
			problem = messages[i].problem
		}
	}
	switch {
	case deep:
		problem = nestingRefusal
	case batch && (!r.batches || modern):
		// A cancelled call of a modern version gets no answer, and the answer to
		// the batch would wait for it.
		problem = batchRefusal
	case batch && len(raws) == 0:
		problem = "A batch holds at least one message"
	case problem == "":
		problem = r.ids.add(waits, batch)
	}
	if problem == "" {
		if m := messages[0]; !batch && m.request != nil && m.request.Method == "initialize" {
			// Which one the SDK accepts is not known here, so each has to ask for a
			// version with batches.
			r.batches = batching[m.asked] && (r.batches || !r.opened)
			r.opened = true
		}
		return nil, nil, true, nil
	}
	unnamed := false // a message is refused whose ID is not known, or is in use
	ids = &answer{}
	for _, m := range messages {
		if key := idKey(m.id); key != nil && !r.ids.hold(ids, key) {
			unnamed = true
		} else if key != nil {
			refusal = append(refusal, refuse(m.id, problem)...)
		} else if m.problem != "" && (m.request == nil || m.request.ID.IsValid()) {
			unnamed = true
		}
	}
	if unnamed || batch && refusal == nil {
		refusal = append(refusal, refuse(nil, problem)...)
	}
	return refusal, ids, false, nil
}

var nestingRefusal = fmt.Sprintf("A message nests at most %d levels deep", maxNesting)

// nesting is how deep a JSON document nests.
func nesting(doc []byte) int {
	depth, deepest := 0, 0
	quoted := false
	for i := 0; i < len(doc); i++ {
		switch c := doc[i]; {
		case quoted && c == '\\':
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '{' || c == '[':
			depth++
			deepest = max(deepest, depth)
		case c == '}' || c == ']':
			depth--
		}
	}
	return deepest
}

// message is one JSON-RPC message as the SDK reads it.
type message struct {
	request *jsonrpc.Request // nil for an answer, and for what is no message
	id      any              // what a refusal answers to, nil when nothing does
	version string           // the protocol version it names for itself
	asked   string           // the one initialize asks for
	problem string           // why the SDK cannot have it
}

// readMessage reads one message with the SDK's own decoder. A key given twice is a
// problem, because the SDK merges two `_meta` objects and khub's decoder keeps one.
func readMessage(raw []byte) message {
	var m message
	v, _ := canon.DecodeOrderedJSON(raw)
	fields, _ := v.(*omap.Map)
	if fields != nil {
		if _, asks := fields.Get("method"); asks {
			switch id := fields.Value("id").(type) {
			case string, int64, float64, canon.BigInt:
				m.id = id
			}
		}
	}
	decoded, err := jsonrpc.DecodeMessage(raw)
	if err != nil {
		m.problem = "This is no JSON-RPC 2.0 message"
		return m
	}
	m.request, _ = decoded.(*jsonrpc.Request)
	if m.request == nil { // an answer, and khub asks nothing
		return m
	}
	for _, object := range [][]byte{raw, m.request.Params} {
		if canon.RepeatsJSONKey(object) {
			m.problem = "A message gives a key twice"
		}
	}
	if params, ok := fields.Value("params").(*omap.Map); ok {
		m.version = versionIn(params)
		m.asked, _ = params.Value("protocolVersion").(string)
	}
	return m
}

// waitingIDs holds the ID of each request until the bytes of its answer go out. A
// second one under the same ID gets no answer from the SDK, which ends the session when
// it is in a batch, and the answer to one would read as the answer to the other.
type waitingIDs struct {
	mu      sync.Mutex
	ids     map[any]*answer // by idKey
	batched int             // of them in batches
}

// answer is what goes out at once, for one request, for a batch or for a refused line.
type answer struct {
	ids   []any
	batch bool
	left  int // requests without a result
}

// idKey is the value the SDK compares an ID by. It reads 7.0 as 7.
func idKey(id any) any {
	switch n := id.(type) {
	case float64:
		return int64(n)
	case canon.BigInt:
		if f, err := strconv.ParseFloat(n.Literal, 64); err == nil {
			return int64(f)
		}
	}
	return id
}

// add takes the requests of one line, or says why it takes none of them.
func (w *waitingIDs) add(ids []jsonrpc.ID, batch bool) (problem string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	a := &answer{batch: batch, left: len(ids)}
	here := map[any]*answer{}
	for _, id := range ids {
		key := id.Raw()
		if w.ids[key] != nil || here[key] != nil {
			return "A request has the ID of another that waits for its answer"
		}
		here[key] = a
		a.ids = append(a.ids, key)
	}
	if batch {
		if w.batched+len(ids) > maxBatchCalls {
			return fmt.Sprintf("Batches hold at most %d calls until they are answered", maxBatchCalls)
		}
		w.batched += len(ids)
	}
	if w.ids == nil {
		w.ids = here
	}
	maps.Copy(w.ids, here)
	return ""
}

// hold gives a refusal the ID with this idKey, or reports that it is in use.
func (w *waitingIDs) hold(refusal *answer, key any) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ids[key] != nil {
		return false
	}
	if w.ids == nil {
		w.ids = map[any]*answer{}
	}
	w.ids[key] = refusal
	refusal.ids = append(refusal.ids, key)
	return true
}

// result counts the result of one request. It returns the answer that is now whole,
// or nil while a batch has requests left.
func (w *waitingIDs) result(id jsonrpc.ID) *answer {
	w.mu.Lock()
	defer w.mu.Unlock()
	a := w.ids[id.Raw()]
	if a == nil {
		return nil
	}
	if a.left--; a.left > 0 {
		return nil
	}
	return a
}

// release frees the IDs of an answer, if there is one.
func (w *waitingIDs) release(a *answer) {
	if a == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, id := range a.ids {
		delete(w.ids, id)
	}
	if a.batch {
		w.batched -= len(a.ids)
	}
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
// null ID, and so does a message whose ID is long itself or in use.
func (r *lineReader) refuseLong(line []byte) ([]byte, *answer) {
	problem := fmt.Sprintf("A message holds at most %d bytes, and this one has %d", MaxMessage, len(line))
	if canon.CheckJSON(line) != nil { // which also bounds how deep it nests
		return refuse(nil, problem), nil
	}
	msg, err := jsonrpc.DecodeMessage(line)
	if err != nil {
		return refuse(nil, problem), nil
	}
	request, ok := msg.(*jsonrpc.Request)
	if !ok || !request.ID.IsValid() {
		return nil, nil
	}
	id, ids := request.ID.Raw(), &answer{}
	if text, ok := id.(string); ok && len(text) > maxEchoedID || !r.ids.hold(ids, id) {
		id = nil
	}
	return refuse(id, problem), ids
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
	turn    chan struct{} // holds a token while a line is written
	stopped chan struct{}
}

func newLineWriter(out io.Writer) *lineWriter {
	return &lineWriter{out: out, turn: make(chan struct{}, 1), stopped: make(chan struct{})}
}

func (w *lineWriter) Write(p []byte) (int, error) { return w.write(p, func() {}) }

// write runs first once it is this line's turn.
func (w *lineWriter) write(p []byte, first func()) (int, error) {
	select {
	case w.turn <- struct{}{}:
	case <-w.stopped:
		return 0, context.Canceled
	}
	first()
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

// answerWriter is where the SDK writes. The client may use an ID again once it has the
// answer, so the IDs of an answer are free just before its bytes go out.
type answerWriter struct {
	*lineWriter
	ids  *waitingIDs
	busy chan struct{} // holds a token while the SDK writes
	next *answer       // the one its next line carries
}

func newAnswerWriter(lines *lineWriter, ids *waitingIDs) *answerWriter {
	return &answerWriter{lineWriter: lines, ids: ids, busy: make(chan struct{}, 1)}
}

func (w *answerWriter) Write(p []byte) (int, error) {
	return w.write(p, func() { w.ids.release(w.next) })
}

// send has the SDK write a response. Of a batch the SDK writes the last alone, and then
// the whole of it.
func (w *answerWriter) send(ctx context.Context, id jsonrpc.ID, write func() error) error {
	select {
	case w.busy <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-w.busy }()
	w.next = w.ids.result(id)
	return write()
}

// drop frees the ID of a request that gets no answer.
func (w *answerWriter) drop(id jsonrpc.ID) {
	w.ids.release(w.ids.result(id))
}
