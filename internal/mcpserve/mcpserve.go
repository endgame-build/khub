// Package mcpserve speaks the Model Context Protocol on a pair of streams. It
// is the one package that imports the MCP SDK, and it knows nothing about
// khub's commands: internal/cli hands it the tools and runs each call.
package mcpserve

import (
	"bufio"
	"context"
	"errors"
	"io"
	"reflect"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/omap"
)

// anyOutputSince is the first protocol version whose outputSchema and
// structuredContent may be any JSON value. Earlier versions take objects only.
const anyOutputSince = "2026-07-28"

// lastWrites is how long a stopped server keeps writing to a client that does
// not read.
const lastWrites = 2 * time.Second

// Tool is one tool as tools/list describes it. Every tool is read-only.
type Tool struct {
	Name        string
	Description string
	Input       *omap.Map
	Output      *omap.Map
}

// Result is the answer to one call. JSON is the document the tool printed, or
// "" when it printed none; Notes are further text blocks. Failed marks a call
// that was refused or could not run.
type Result struct {
	JSON   string
	Notes  []string
	Failed bool
}

// Server is what the protocol layer needs from khub.
type Server struct {
	Name         string
	Version      string
	Instructions string

	// Tools describes the tools. It runs at start and again for each
	// tools/list, so a schema edit shows without a restart. The names must not
	// change between calls.
	Tools func() []Tool

	// Call runs one tool. args is the client's JSON, empty when it sent none.
	Call func(ctx context.Context, tool string, args []byte) Result
}

// Serve answers requests from in on out until in ends, then returns nil once
// every call already read is answered. It opens no socket.
func (s Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	server := mcp.NewServer(
		&mcp.Implementation{Name: s.Name, Version: s.Version},
		&mcp.ServerOptions{
			Instructions: s.Instructions,
			// Tools only: no logging, and no list-changed notifications.
			Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
			// The list depends on this workspace's schema, which can change.
			SetCacheable: func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) {
				c.TTLMs, c.CacheScope = 0, "private"
			},
		})
	for _, t := range s.Tools() {
		server.AddTool(definition(t), s.handler(ctx, t.Name))
	}
	// The first one is outermost: it trims the list the second refreshed.
	server.AddReceivingMiddleware(objectsOnlyBefore(anyOutputSince), s.refreshList)

	ids := &waitingIDs{}
	lines := newLineWriter(out)
	defer context.AfterFunc(ctx, func() { time.AfterFunc(lastWrites, lines.stop) })()
	refused, done := make(refusals, maxRefusals), make(chan struct{})
	defer close(done)
	go refused.write(done)
	reader := &lineReader{in: bufio.NewReader(in), ids: ids,
		refuse: func(refusal []byte, held *answer) {
			refused <- func() { _, _ = lines.write(refusal, func() { ids.release(held) }) }
		}}
	answers := newAnswerWriter(lines, ids)
	err := server.Run(ctx, drainTransport{&mcp.IOTransport{Reader: io.NopCloser(reader), Writer: answers}, refused, answers})
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func definition(t Tool) *mcp.Tool {
	return &mcp.Tool{
		Name:         t.Name,
		Description:  t.Description,
		InputSchema:  mustEncode(t.Input),
		OutputSchema: mustEncode(t.Output),
		Annotations:  &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: new(bool)},
	}
}

// handler runs one tool. The SDK ends a request's context when the client
// cancels it, and until ends it when the server stops.
func (s Server) handler(until context.Context, name string) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(until, cancel)()
		return toolResult(s.Call(ctx, name, req.Params.Arguments)), nil
	}
}

// toolResult carries the document twice: as structured content, and as text
// for a client that reads text alone. A failed call has no structured content,
// because an error envelope does not match the tool's output schema.
func toolResult(r Result) *mcp.CallToolResult {
	res := &mcp.CallToolResult{Content: []mcp.Content{}, IsError: r.Failed}
	if r.JSON != "" {
		res.Content = append(res.Content, &mcp.TextContent{Text: r.JSON})
		if !r.Failed {
			res.StructuredContent = rawJSON(r.JSON)
		}
	}
	for _, note := range r.Notes {
		res.Content = append(res.Content, &mcp.TextContent{Text: note})
	}
	return res
}

// refreshList answers tools/list from the tools as they are now. The SDK's own
// registry routes calls and refuses unknown names.
func (s Server) refreshList(next mcp.MethodHandler) mcp.MethodHandler {
	var building sync.Mutex // each build reads the schema, so one at a time
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		res, err := next(ctx, method, req)
		list, ok := res.(*mcp.ListToolsResult)
		if err != nil || !ok {
			return res, err
		}
		building.Lock()
		defer building.Unlock()
		now := map[string]*mcp.Tool{}
		for _, t := range s.Tools() {
			now[t.Name] = definition(t)
		}
		for i, t := range list.Tools {
			if fresh := now[t.Name]; fresh != nil {
				list.Tools[i] = fresh
			}
		}
		return list, nil
	}
}

// objectsOnlyBefore keeps a client on an older protocol version working: it
// drops an output schema and a structured result that version cannot carry.
// The text block holds the same document, so nothing is lost.
//
// A request is on the newer version only when it says so itself. A session that
// `initialize` opened is on an older one, whatever version the client asked for.
func objectsOnlyBefore(version string) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if err != nil {
				return res, err
			}
			switch r := res.(type) {
			case *mcp.ListToolsResult:
				if statedVersion(req) < version {
					for i, t := range r.Tools {
						if raw, ok := t.OutputSchema.(rawJSON); ok && !raw.describesObject() {
							older := *t
							older.OutputSchema = nil
							r.Tools[i] = &older
						}
					}
				}
			case *mcp.CallToolResult:
				if statedVersion(req) < version {
					if raw, ok := r.StructuredContent.(rawJSON); ok && raw[0] != '{' {
						r.StructuredContent = nil
					}
				}
			}
			return res, nil
		}
	}
}

// statedVersion is the protocol version a request names for itself, or "".
func statedVersion(req mcp.Request) string {
	params := req.GetParams()
	if params == nil || reflect.ValueOf(params).IsNil() {
		return ""
	}
	version, _ := params.GetMeta()[mcp.MetaKeyProtocolVersion].(string)
	return version
}

// rawJSON is a document already encoded by internal/canon, which the SDK's
// encoder copies into the message.
type rawJSON string

// MarshalJSON hands the document over as it is.
func (r rawJSON) MarshalJSON() ([]byte, error) { return []byte(r), nil }

func (r rawJSON) describesObject() bool {
	v, err := canon.DecodeOrderedJSONStrict([]byte(r))
	if err != nil {
		return false
	}
	schema, ok := v.(*omap.Map)
	return ok && schema.Value("type") == "object"
}

// mustEncode renders a schema khub built itself, which always encodes.
func mustEncode(schema *omap.Map) rawJSON {
	doc, err := canon.EncodeCLI(schema)
	if err != nil {
		panic(err)
	}
	return rawJSON(doc)
}
