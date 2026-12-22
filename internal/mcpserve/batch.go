package mcpserve

import (
	"bufio"
	"bytes"
	"errors"
	"io"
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

// lineReader hands the SDK one line at a time and refuses a batch the session's
// version does not have. The SDK would end the connection on one, or run it and
// leave a call unanswered.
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
		if refusal := r.judge(r.rest); refusal != nil {
			r.rest = nil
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
// line to the length the SDK takes.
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
	batch := bytes.HasPrefix(bytes.TrimSpace(line), []byte("["))
	if batch && r.batches || !batch && r.opened {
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
	if !ok {
		return nil
	}
	var answers []byte
	for _, message := range messages {
		if call, ok := message.(*omap.Map); ok && call.Value("method") != nil && call.Value("id") != nil {
			answers = append(answers, refuseBatch(call.Value("id"))...)
		}
	}
	if answers == nil {
		return refuseBatch(nil)
	}
	return answers
}

func refuseBatch(id any) []byte {
	problem, answer := omap.New(), omap.New()
	problem.Set("code", int64(jsonrpc.CodeInvalidRequest))
	problem.Set("message", batchRefusal)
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
