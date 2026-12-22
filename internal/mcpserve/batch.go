package mcpserve

import (
	"bufio"
	"bytes"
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

// MaxMessage caps the bytes of one message, and with them everything a client
// can put in a call. It is the longest argument Linux passes to a program.
const MaxMessage = 128 << 10

// lineReader hands the SDK one line at a time. It refuses a message past
// MaxMessage before anything parses it, and a batch the session's version does
// not have. The SDK would end the connection on such a batch, or run it and leave
// a call unanswered.
type lineReader struct {
	in  *bufio.Reader
	out io.Writer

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
		} else if refusal = r.judge(r.rest); refusal != nil {
			r.rest = nil
		}
		if refusal != nil {
			if _, err := r.out.Write(refusal); err != nil {
				r.err = err
			}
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

// judge returns the answer that refuses line, or nil to let the SDK have it.
// Input that does not parse is the SDK's to report.
func (r *lineReader) judge(line []byte) []byte {
	if !bytes.HasPrefix(bytes.TrimSpace(line), []byte("[")) && r.opened {
		return nil
	}
	v, err := canon.DecodeOrderedJSONStrict(line)
	if err != nil {
		return nil
	}
	if request, ok := v.(*omap.Map); ok && request.Value("method") == "initialize" {
		r.opened = true
		if params, ok := request.Value("params").(*omap.Map); ok {
			version, _ := params.Value("protocolVersion").(string)
			r.batches = batching[version]
		}
	}
	messages, ok := v.([]any)
	if !ok || r.batches && !slices.ContainsFunc(messages, statesVersion) {
		return nil
	}
	var answers []byte
	for _, message := range messages {
		if call, ok := message.(*omap.Map); ok && call.Value("method") != nil && call.Value("id") != nil {
			answers = append(answers, refuse(call.Value("id"), batchRefusal)...)
		}
	}
	if answers == nil {
		return refuse(nil, batchRefusal)
	}
	return answers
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

// refuseLong answers a message past MaxMessage. A notification takes no answer.
// What cannot be read as one message, a batch included, gets one answer with a
// null ID.
func refuseLong(line []byte) []byte {
	problem := fmt.Sprintf("A message holds at most %d bytes, and this one has %d", MaxMessage, len(line))
	msg, err := jsonrpc.DecodeMessage(line)
	if err != nil {
		return refuse(nil, problem)
	}
	request, ok := msg.(*jsonrpc.Request)
	if !ok || !request.ID.IsValid() {
		return nil
	}
	return refuse(request.ID.Raw(), problem)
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

// lineWriter keeps the lines of the SDK and of lineReader apart.
type lineWriter struct {
	mu  sync.Mutex
	out io.Writer
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.out.Write(p)
}

// Close leaves the stream to its owner.
func (w *lineWriter) Close() error { return nil }
