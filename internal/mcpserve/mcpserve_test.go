package mcpserve

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/omap"
)

const modernMeta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28",` +
	`"io.modelcontextprotocol/clientInfo":{"name":"test","version":"0"},"io.modelcontextprotocol/clientCapabilities":{}}`

func schemaOf(kind string) *omap.Map {
	s := omap.New()
	s.Set("type", kind)
	return s
}

// testServer has one tool that answers with an object and one with a list. The
// list tool runs hold first.
func testServer(hold func(ctx context.Context)) Server {
	return Server{
		Name: "khub", Version: "0",
		Tools: func() []Tool {
			return []Tool{
				{Name: "list", Input: schemaOf("object"), Output: schemaOf("array")},
				{Name: "object", Input: schemaOf("object"), Output: schemaOf("object")},
			}
		},
		Call: func(ctx context.Context, tool string, _ []byte) Result {
			if tool == "object" {
				return Result{JSON: `{"a": 1}`, Notes: []string{"note: cut"}}
			}
			hold(ctx)
			return Result{JSON: `[1]`}
		},
	}
}

func serve(t *testing.T, s Server, lines ...string) (map[string]map[string]any, error) {
	t.Helper()
	var out strings.Builder
	err := s.Serve(t.Context(), strings.NewReader(strings.Join(lines, "\n")+"\n"), &out)
	answers := map[string]map[string]any{}
	scan := bufio.NewScanner(strings.NewReader(out.String()))
	for scan.Scan() {
		var msg map[string]any
		if err := json.Unmarshal(scan.Bytes(), &msg); err != nil {
			t.Fatalf("not a protocol message: %s", scan.Text())
		}
		answers[fmt.Sprint(msg["id"])] = msg
	}
	return answers, err
}

func call(id int, method, params string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":{%s}}`, id, method, params)
}

func none(context.Context) {}

func result(msg map[string]any) map[string]any {
	r, _ := msg["result"].(map[string]any)
	return r
}

// A client may write its requests and close the pipe at once.
func TestEndOfInputWaitsForAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slow := testServer(func(context.Context) { time.Sleep(time.Minute) })
		lines := []string{}
		for id := range 20 {
			lines = append(lines, call(id, "tools/call", `"name":"list",`+modernMeta))
		}
		answers, err := serve(t, slow, lines...)
		if err != nil {
			t.Fatal(err)
		}
		for id := range 20 {
			if result(answers[fmt.Sprint(id)])["structuredContent"] == nil {
				t.Errorf("call %d has no answer: %v", id, answers[fmt.Sprint(id)])
			}
		}
	})
}

const cancelSeven = `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7,` + modernMeta + `}}`

// writerFunc is a writer that runs a function.
type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// A client may send its next call under the same ID while the write that
// carried the first answer has yet to return.
func TestReusedIDIsAnswered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testServer(func(ctx context.Context) {
			select {
			case <-ctx.Done():
			case <-time.After(time.Minute):
			}
		})
		in, client := io.Pipe()
		var out strings.Builder
		first := true
		err := make(chan error)
		go func() {
			err <- s.Serve(t.Context(), in, writerFunc(func(p []byte) (int, error) {
				out.Write(p)
				if first {
					first = false
					fmt.Fprintln(client, call(7, "tools/call", `"name":"list",`+modernMeta))
					client.Close()
					time.Sleep(time.Second)
				}
				return len(p), nil
			}))
		}()
		fmt.Fprintln(client, call(7, "tools/call", `"name":"object",`+modernMeta))
		if err := <-err; err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(out.String(), `"structuredContent"`); got != 2 {
			t.Errorf("%d of 2 calls were answered: %s", got, out.String())
		}
	})
}

// A second call under an ID still in use is refused, and the server ends.
func TestDuplicateIDDoesNotHoldTheServerOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slow := testServer(func(context.Context) { time.Sleep(time.Minute) })
		line := call(7, "tools/call", `"name":"list",`+modernMeta)
		answers, err := serve(t, slow, line, line)
		if err != nil || result(answers["7"])["structuredContent"] == nil {
			t.Errorf("the first call has no answer: %v, %v", answers, err)
		}
	})
}

// A cancelled call stops, gets no answer, and does not hold the server open.
func TestCancelledCallGetsNoAnswer(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	s := testServer(func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		close(stopped)
	})
	in, client := io.Pipe()
	var out strings.Builder
	done := make(chan error)
	go func() { done <- s.Serve(t.Context(), in, &out) }()
	fmt.Fprintln(client, call(7, "tools/call", `"name":"list",`+modernMeta))
	<-started
	fmt.Fprintln(client, cancelSeven)
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the cancellation did not reach the call")
	}
	client.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Errorf("a cancelled call was answered: %s", out.String())
	}
}

// A cancellation may arrive before its call starts, and then the call may
// never run. It gets no answer either way.
func TestCallCancelledAtOnceGetsNoAnswer(t *testing.T) {
	s := testServer(func(ctx context.Context) { <-ctx.Done() })
	answers, err := serve(t, s, call(7, "tools/call", `"name":"list",`+modernMeta), cancelSeven)
	if err != nil {
		t.Fatal(err)
	}
	if len(answers) != 0 {
		t.Errorf("a cancelled call was answered: %v", answers)
	}
}

// A batch is answered as a whole, so a cancelled call in it must not hold back
// the answers to the others.
func TestCancelledCallDoesNotHoldBackItsBatch(t *testing.T) {
	started := make(chan struct{})
	s := testServer(func(ctx context.Context) {
		close(started)
		<-ctx.Done()
	})
	in, client := io.Pipe()
	var out strings.Builder
	done := make(chan error)
	go func() { done <- s.Serve(t.Context(), in, &out) }()
	fmt.Fprintln(client, call(1, "initialize", `"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"0"}`))
	fmt.Fprintln(client, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	fmt.Fprintln(client, "["+call(7, "tools/call", `"name":"list"`)+","+call(8, "tools/call", `"name":"object"`)+"]")
	<-started
	fmt.Fprintln(client, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`)
	client.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	var batch []map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &batch); err != nil || len(batch) != 2 {
		t.Fatalf("the batch was not answered: %s", out.String())
	}
	if result(batch[1])["structuredContent"] == nil {
		t.Errorf("the call beside the cancelled one has no answer: %v", batch[1])
	}
}

// A version without batches refuses one, call by call, and the session goes on.
func TestBatchIsRefused(t *testing.T) {
	hello := func(version string) string {
		return call(1, "initialize", `"protocolVersion":"`+version+`","capabilities":{},"clientInfo":{"name":"t","version":"0"}`)
	}
	for name, c := range map[string]struct{ open, meta string }{
		"2026-07-28":                       {"", "," + modernMeta},
		"2025-06-18":                       {hello("2025-06-18"), ""},
		"2025-11-25":                       {hello("2025-11-25"), ""},
		"2026-07-28 asked by initialize":   {hello("2026-07-28"), ""},
		"batch before any session is open": {"", ""},
	} {
		lines := []string{
			"[" + call(7, "tools/call", `"name":"list"`+c.meta) + "," + call(8, "tools/call", `"name":"object"`+c.meta) + "," + cancelSeven + "]",
			cancelSeven,
			call(9, "tools/call", `"name":"object",`+modernMeta),
		}
		if c.open != "" {
			lines = append([]string{c.open, `{"jsonrpc":"2.0","method":"notifications/initialized"}`}, lines...)
			lines[len(lines)-1] = call(9, "tools/call", `"name":"object"`)
		}
		answers, err := serve(t, testServer(func(context.Context) { t.Errorf("%s: a call of the batch ran", name) }), lines...)
		if err != nil {
			t.Errorf("%s: the batch ended the session: %v", name, err)
		}
		for _, id := range []string{"7", "8"} {
			if problem, _ := answers[id]["error"].(map[string]any); problem["code"] != -32600.0 {
				t.Errorf("%s: call %s of the batch is answered with %v", name, id, answers[id])
			}
		}
		if result(answers["9"]) == nil {
			t.Errorf("%s: the call after the batch has no answer: %v", name, answers["9"])
		}
	}
	for _, empty := range []string{"[]", " [1]", "[" + cancelSeven + "]"} {
		answers, err := serve(t, testServer(none), empty)
		if err != nil || answers["<nil>"]["error"] == nil {
			t.Errorf("%s: %v, %v", empty, answers, err)
		}
	}
}

// A batch is answered on a version that has them, however the client spells the
// initialize that opened it.
func TestBatchIsAnsweredWhereItBelongs(t *testing.T) {
	for _, method := range []string{"initialize", `\u0069nitialize`} {
		var out strings.Builder
		in := strings.Join([]string{
			`{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			"[" + call(7, "tools/call", `"name":"list"`) + "," + call(8, "tools/call", `"name":"object"`) + "]",
		}, "\n") + "\n"
		if err := testServer(none).Serve(t.Context(), strings.NewReader(in), &out); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		var batch []map[string]any
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &batch); err != nil || len(batch) != 2 || result(batch[0]) == nil || result(batch[1]) == nil {
			t.Errorf("%s: the batch is answered with %s", method, lines[len(lines)-1])
		}
	}
}

// A call that states 2026-07-28 may be cancelled without an answer, and a batch
// is answered as a whole, so the two do not mix.
func TestBatchHoldsNoCallOfAVersionWithoutBatches(t *testing.T) {
	answers, err := serve(t, testServer(func(context.Context) { t.Error("a call of the batch ran") }),
		call(1, "initialize", `"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"0"}`),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		"["+call(7, "tools/call", `"name":"list",`+modernMeta)+","+call(8, "tools/call", `"name":"object"`)+"]",
		cancelSeven)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"7", "8"} {
		if problem, _ := answers[id]["error"].(map[string]any); problem["code"] != -32600.0 {
			t.Errorf("call %s of the batch is answered with %v", id, answers[id])
		}
	}
}

// The version a call states decides whether its cancellation silences it,
// whatever version opened the session.
func TestCancellationFollowsTheCallsOwnVersion(t *testing.T) {
	open := []string{
		call(1, "initialize", `"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"0"}`),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
	}
	for name, c := range map[string]struct {
		open     []string
		meta     string
		answered bool
	}{
		"2026-07-28 alone":                      {nil, "," + modernMeta, false},
		"2026-07-28 in a session of 2025-11-25": {open, "," + modernMeta, false},
		"2025-11-25":                            {open, "", true},
	} {
		started := make(chan struct{})
		s := testServer(func(ctx context.Context) {
			close(started)
			<-ctx.Done()
		})
		in, client := io.Pipe()
		var out strings.Builder
		done := make(chan error)
		go func() { done <- s.Serve(t.Context(), in, &out) }()
		for _, line := range append(slices.Clone(c.open), call(7, "tools/call", `"name":"list"`+c.meta)) {
			fmt.Fprintln(client, line)
		}
		<-started
		fmt.Fprintln(client, cancelSeven)
		client.Close()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(out.String(), `"id":7`); got != c.answered {
			t.Errorf("%s: answered %v, want %v: %s", name, got, c.answered, out.String())
		}
	}
}

// A message past the limit is refused by its ID before anything reads it, and
// the session goes on.
func TestLongMessageIsRefused(t *testing.T) {
	pad := func(line string, length int) string {
		return strings.Replace(line, "PAD", strings.Repeat("x", length-len(line)+len("PAD")), 1)
	}
	hello := call(1, "initialize", `"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"0"}`)
	object := `"name":"object","arguments":{"a":"PAD"}`
	tooLong := MaxMessage // the newline is one byte more
	for name, c := range map[string]struct{ line, id string }{
		"a call":             {pad(call(7, "tools/call", object), tooLong), "7"},
		"an ID after params": {pad(`{"jsonrpc":"2.0","method":"tools/call","params":{`+object+`},"id":"s"}`, tooLong), "s"},
		"a tool name":        {pad(call(7, "tools/call", `"name":"PAD"`), tooLong), "7"},
		"a batch":            {pad("["+call(7, "tools/call", object)+"]", tooLong), "<nil>"},
		"no JSON":            {pad("{PAD", tooLong), "<nil>"},
		"a deep one":         {strings.Repeat("[", 1_000_000), "<nil>"},
		"a notification":     {pad(`{"jsonrpc":"2.0","method":"PAD"}`, tooLong), ""},
	} {
		s := testServer(none)
		s.Call = func(context.Context, string, []byte) Result {
			t.Errorf("%s: a tool ran", name)
			return Result{JSON: "{}"}
		}
		answers, err := serve(t, s, hello, c.line, call(9, "tools/list", ""))
		if err != nil || result(answers["9"]) == nil {
			t.Errorf("%s: the session did not go on: %v", name, err)
		}
		if c.id == "" {
			if len(answers) != 2 {
				t.Errorf("%s was answered: %v", name, answers)
			}
			continue
		}
		if problem, _ := answers[c.id]["error"].(map[string]any); problem["code"] != -32600.0 {
			t.Errorf("%s is answered with %.200v", name, answers[c.id])
		}
	}
	answers, err := serve(t, testServer(none), hello, pad(call(7, "tools/call", object), MaxMessage-1))
	if err != nil || result(answers["7"]) == nil {
		t.Errorf("a message at the limit is refused: %.200v, %v", answers["7"], err)
	}
}

// A message may be longer than one read, and the last may lack its newline. The
// SDK gets each with nothing but a newline after it, and no blank line.
func TestLineReaderPassesMessagesWhole(t *testing.T) {
	long, short := call(1, "x", `"a":"`+strings.Repeat("x", 100_000)+`"`), call(2, "x", "")
	in := long + " \t\r\n \n\n " + short
	got, err := io.ReadAll(&lineReader{in: bufio.NewReader(strings.NewReader(in)), ids: &waitingIDs{}})
	if want := long + "\n" + short + "\n"; err != nil || string(got) != want {
		t.Errorf("read %d bytes, want %d: %v", len(got), len(want), err)
	}
}

// White space after a message is part of no message.
func TestWhiteSpaceAfterAMessageKeepsTheSession(t *testing.T) {
	answers, err := serve(t, testServer(none), call(7, "ping", modernMeta)+" ", call(8, "ping", modernMeta)+"\t\r", call(9, "ping", modernMeta))
	if err != nil || len(answers) != 3 {
		t.Errorf("%d answers: %v", len(answers), err)
	}
}

// A long message may nest as deep as it has room to.
func TestLongNestedMessageIsRefused(t *testing.T) {
	const levels = 7_000_000
	deep := strings.Repeat("[", levels) + strings.Repeat("]", levels)
	for name, line := range map[string]string{
		"params": `{"jsonrpc":"2.0","id":1,"method":"x","params":` + deep + `}`,
		"id":     `{"jsonrpc":"2.0","method":"x","id":` + deep + `}`,
	} {
		refusal, _ := (&lineReader{ids: &waitingIDs{}}).refuseLong([]byte(line))
		if got := string(refusal); !strings.Contains(got, "-32600") || len(got) > 1000 {
			t.Errorf("%s: %.200s", name, got)
		}
	}
}

// Stopping the server stops the calls it is running.
func TestStoppingTheServerStopsItsCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, stopped := make(chan struct{}), false
		s := testServer(func(ctx context.Context) {
			close(started)
			select {
			case <-ctx.Done():
				stopped = true
			case <-time.After(time.Hour):
			}
		})
		in, client := io.Pipe()
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan error)
		go func() { done <- s.Serve(ctx, in, io.Discard) }()
		fmt.Fprintln(client, call(7, "tools/call", `"name":"list",`+modernMeta))
		<-started
		stop()
		if err := <-done; err != nil || !stopped {
			t.Errorf("the server returned %v, and its call was stopped: %v", err, stopped)
		}
		client.Close()
	})
}

// The server offers no notifications, so a subscription ends at once and the end
// of input does not wait for it.
func TestSubscriptionDoesNotHoldTheServerOpen(t *testing.T) {
	done := make(chan error)
	go func() {
		_, err := serve(t, testServer(none), call(1, "subscriptions/listen", `"notifications":{"toolsListChanged":true,"resourceSubscriptions":["file:///a"]},`+modernMeta))
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the server did not stop")
	}
}

func TestBadInputEndsTheServerWithAnError(t *testing.T) {
	if _, err := serve(t, testServer(none), `{bad`); err == nil {
		t.Error("malformed input ended the server as if it had closed")
	}
}

// Versions before 2026-07-28 carry objects only. The text block still holds
// the document.
func TestOlderVersionsGetObjectsOnly(t *testing.T) {
	for asked, version := range map[string]string{
		"2024-11-05": "2024-11-05", "2025-06-18": "2025-06-18", "2025-11-25": "2025-11-25",
		// initialize opens none of these, so the session is on an older version.
		"2026-07-28": "2025-11-25", "2027-01-01": "2025-11-25",
	} {
		s := testServer(none)
		in, client := io.Pipe()
		out, server := io.Pipe()
		done := make(chan error)
		go func() { done <- s.Serve(t.Context(), in, server) }()
		read := bufio.NewReader(out)
		ask := func(line string) map[string]any {
			t.Helper()
			fmt.Fprintln(client, line)
			raw, err := read.ReadBytes('\n')
			if err != nil {
				t.Fatal(err)
			}
			var msg map[string]any
			if err := json.Unmarshal(raw, &msg); err != nil {
				t.Fatal(err)
			}
			return result(msg)
		}
		hello := ask(call(1, "initialize", `"protocolVersion":"`+asked+`","capabilities":{},"clientInfo":{"name":"t","version":"0"}`))
		if hello["protocolVersion"] != version {
			t.Errorf("%s was negotiated as %v", asked, hello["protocolVersion"])
		}
		fmt.Fprintln(client, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
		described := []string{}
		for _, tool := range ask(call(2, "tools/list", ""))["tools"].([]any) {
			if tool := tool.(map[string]any); tool["outputSchema"] != nil {
				described = append(described, tool["name"].(string))
			}
		}
		if !slices.Equal(described, []string{"object"}) {
			t.Errorf("%s: tools with an output schema: %v", version, described)
		}
		list := ask(call(3, "tools/call", `"name":"list"`))
		if _, sent := list["structuredContent"]; sent || fmt.Sprint(list["content"]) != "[map[text:[1] type:text]]" {
			t.Errorf("%s: a list answers with %v", version, list)
		}
		if object := ask(call(4, "tools/call", `"name":"object"`)); object["structuredContent"] == nil {
			t.Errorf("%s: an object lost its structured content: %v", version, object)
		}
		client.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

// tools/list describes the workspace as it is now, not as it was at start.
func TestToolsListIsFresh(t *testing.T) {
	s, reads := testServer(none), 0
	tools := s.Tools
	s.Tools = func() []Tool {
		reads++
		list := tools()
		list[0].Description = fmt.Sprintf("read %d", reads)
		return list
	}
	answers, err := serve(t, s, call(1, "tools/list", modernMeta))
	if err != nil {
		t.Fatal(err)
	}
	listed := result(answers["1"])["tools"].([]any)
	if got := listed[0].(map[string]any)["description"]; got != "read 2" {
		t.Errorf("tools/list answered with the description %v", got)
	}
}

const oldSession = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},` +
	`"clientInfo":{"name":"t","version":"0"}}}` + "\n" + `{"jsonrpc":"2.0","method":"notifications/initialized"}`

// A value spread over lines would pass both checks of a line, so it ends the
// session, as does a second value on one line.
func TestMessageStaysOnItsLine(t *testing.T) {
	message := call(7, "tools/call", `"name":"list",`+modernMeta)
	for name, line := range map[string]string{
		"a request over two lines": strings.Replace(message, ",", ",\n", 1),
		"a batch over three lines": "[\n" + message + "\n]",
		"two requests on one line": message + "\r" + message,
	} {
		if _, err := serve(t, testServer(func(context.Context) { t.Errorf("%s: the call ran", name) }), line); err == nil {
			t.Errorf("%s: the session went on", name)
		}
	}
}

// The SDK keeps the version of the initialize it accepts, which need not be the first.
// It ends the session on a batch when that version has none.
func TestBatchAfterARefusedInitialize(t *testing.T) {
	hello := func(id int, version, more string) string {
		return call(id, "initialize", `"protocolVersion":"`+version+`","capabilities":{},"clientInfo":{"name":"t","version":"0"}`+more)
	}
	answers, err := serve(t, testServer(none), hello(1, "2025-03-26", ","+modernMeta), hello(2, "2025-06-18", ""),
		"["+call(7, "ping", "")+"]", call(9, "ping", ""))
	if err != nil || answers["1"]["error"] == nil || answers["7"]["error"] == nil || result(answers["9"]) == nil {
		t.Errorf("%v, %v", answers, err)
	}
}

// A refusal names the last ID of a message that gives two, as the SDK reads it.
func TestBatchWithARepeatedKeyIsRefused(t *testing.T) {
	twice := func(params string) string {
		return strings.Replace(call(7, "tools/call", params), `"id":7`, `"id":6,"id":7`, 1)
	}
	for name, lines := range map[string][]string{
		"no session":  {"[" + twice(`"name":"list"`) + "]"},
		"old session": {oldSession, "[" + twice(`"name":"list",`+modernMeta) + "]"},
	} {
		answers, err := serve(t, testServer(func(context.Context) { t.Errorf("%s: the call ran", name) }), lines...)
		if problem, _ := answers["7"]["error"].(map[string]any); err != nil || problem["code"] != -32600.0 {
			t.Errorf("%s: %v, %v", name, answers["7"], err)
		}
	}
}

// The SDK holds a batch's answers until the last, so the calls in open batches
// are counted, and an answered batch makes room again.
func TestBatchesHoldALimitedNumberOfCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		in, client := io.Pipe()
		back, out := io.Pipe()
		done := make(chan error)
		go func() {
			done <- testServer(func(context.Context) { <-release }).Serve(t.Context(), in, out)
			out.Close()
		}()
		lines := bufio.NewScanner(back)
		read := func() string {
			lines.Scan()
			return lines.Text()
		}
		batch := func(from, n int) string {
			calls := make([]string, n)
			for i := range calls {
				calls[i] = call(from+i, "tools/call", `"name":"list"`)
			}
			return "[" + strings.Join(calls, ",") + "]"
		}
		fmt.Fprintln(client, oldSession)
		read()
		fmt.Fprintln(client, batch(100, maxBatchCalls))
		fmt.Fprintln(client, batch(200, 1))
		for _, method := range []string{`"method":"tools/call"`, `"method":null`} {
			if got := read(); !strings.Contains(got, `"id": 200`) || !strings.Contains(got, "-32600") {
				t.Errorf("%s: a batch past the limit is answered with %.200s", method, got)
			}
			if method == `"method":"tools/call"` { // the SDK answers a null method too
				fmt.Fprintln(client, `[{"jsonrpc":"2.0","id":200,"method":null}]`)
			}
		}
		close(release)
		if got := read(); strings.Count(got, `"result"`) != maxBatchCalls {
			t.Errorf("the full batch is answered with %.200s", got)
		}
		fmt.Fprintln(client, batch(300, 1))
		if got := read(); !strings.HasPrefix(got, "[") || !strings.Contains(got, `"result"`) {
			t.Errorf("the batch after it is answered with %.200s", got)
		}
		client.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

// The refusal of a long message does not repeat a long ID.
func TestLongIDIsNotRepeated(t *testing.T) {
	id := strings.Repeat("\x7f", MaxMessage)
	got, _ := (&lineReader{ids: &waitingIDs{}}).refuseLong([]byte(`{"jsonrpc":"2.0","id":"` + id + `","method":"x"}`))
	if len(got) > 1000 || !strings.Contains(string(got), `"id": null`) {
		t.Errorf("refused with %d bytes: %.200s", len(got), got)
	}
}

// A server whose client stops reading takes in a limited number of calls, and
// stops when it is told to.
func TestClientThatDoesNotRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var ran atomic.Int32
		in, client := io.Pipe()
		back, out := io.Pipe() // never read
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan error)
		go func() { done <- testServer(func(context.Context) { ran.Add(1) }).Serve(ctx, in, out) }()
		go func() {
			for i := range 3 * maxWaiting {
				fmt.Fprintln(client, call(i, "tools/call", `"name":"list",`+modernMeta))
			}
		}()
		synctest.Wait()
		if n := ran.Load(); n != maxWaiting {
			t.Errorf("%d calls ran, want %d", n, maxWaiting)
		}
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
		back.Close()
		in.Close()
	})
}

// At the limit a request is refused and a cancellation still gets through, which
// makes room for the next.
func TestCancellationIsReadAtTheLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		in, client := io.Pipe()
		back, out := io.Pipe()
		done := make(chan error)
		go func() {
			done <- testServer(func(ctx context.Context) { <-ctx.Done() }).Serve(t.Context(), in, out)
			out.Close()
		}()
		lines := bufio.NewScanner(back)
		var answers []string
		go func() {
			for lines.Scan() {
				answers = append(answers, lines.Text())
			}
		}()
		send := func(id int) {
			fmt.Fprintln(client, call(id, "tools/call", `"name":"list",`+modernMeta))
			synctest.Wait()
		}
		for i := range maxWaiting {
			send(i)
		}
		if len(answers) != 0 {
			t.Fatalf("a call inside the limit is answered with %.200s", answers[0])
		}
		send(1000)
		if len(answers) != 1 || !strings.Contains(answers[0], `"id":1000`) || !strings.Contains(answers[0], "-32000") {
			t.Fatalf("a call past the limit is answered with %.300v", answers)
		}
		fmt.Fprintln(client, cancelSeven)
		synctest.Wait()
		send(1001)
		if len(answers) != 1 {
			t.Errorf("the call after a cancelled one is answered with %.200s", answers[1])
		}
		for i := range maxWaiting {
			fmt.Fprintln(client, strings.Replace(cancelSeven, "7", strconv.Itoa(i), 1))
		}
		fmt.Fprintln(client, strings.Replace(cancelSeven, "7", "1001", 1))
		client.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

// A client that does not read can still cancel: no refusal holds up what follows
// it on the input.
func TestCancellationIsReadBehindARefusal(t *testing.T) {
	for name, refused := range map[string]func(io.Writer){
		"a batch": func(client io.Writer) { fmt.Fprintln(client, "["+call(1000, "x", modernMeta)+"]") },
		"a long message": func(client io.Writer) {
			fmt.Fprintln(client, call(1000, "x", `"a":"`+strings.Repeat("a", MaxMessage)+`"`))
		},
		"calls past the limit": func(client io.Writer) {
			for i := range maxWaiting + 3 {
				fmt.Fprintln(client, call(1000+i, "tools/call", `"name":"list",`+modernMeta))
			}
		},
	} {
		synctest.Test(t, func(t *testing.T) {
			cancelled := 0
			in, client := io.Pipe()
			back, out := io.Pipe() // never read
			ctx, stop := context.WithCancel(t.Context())
			done := make(chan error)
			go func() {
				done <- testServer(func(ctx context.Context) {
					select {
					case <-ctx.Done():
						cancelled++
					case <-time.After(time.Hour):
					}
				}).Serve(ctx, in, out)
			}()
			fmt.Fprintln(client, call(7, "tools/call", `"name":"list",`+modernMeta))
			synctest.Wait()                                   // the call runs
			fmt.Fprintln(client, call(8, "ping", modernMeta)) // its answer blocks the output
			synctest.Wait()
			go func() {
				refused(client)
				fmt.Fprintln(client, cancelSeven)
			}()
			time.Sleep(time.Minute)
			if synctest.Wait(); cancelled != 1 {
				t.Errorf("%s: %d calls were cancelled, want 1", name, cancelled)
			}
			stop()
			if err := <-done; err != nil {
				t.Error(err)
			}
			back.Close()
			in.Close()
		})
	}
}

// The SDK queues what it is given while the client leaves the answer to initialize
// unread. Of the notifications it gets the first to cancel each request that waits.
func TestNotificationsDoNotPileUp(t *testing.T) {
	cancel := func(id string) string {
		return `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":` + id + `}}`
	}
	waits := func(id string) string {
		return `{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{` + modernMeta + `}}`
	}
	lines := []string{
		waits("7"), waits(`"7"`), waits("8.0"), waits("9007199254740993"),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":1,"progress":1}}`,
		`{"jsonrpc":"2.0","method":"notifications/roots/list_changed"}`,
		`{"jsonrpc":"2.0","method":"x"}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled"}`,
		cancel("6"), cancel("null"), cancel("[7]"), cancel("{}"), cancel("1e400"),
		cancel("7"), cancel("7"), cancel(`"7"`), cancel("8"), cancel("9007199254740993"),
	}
	want := []string{lines[0], lines[1], lines[2], lines[3], cancel("7"), cancel(`"7"`), cancel("8"), cancel("9007199254740993")}
	ids := []jsonrpc.ID{}
	inner, err := (&mcp.IOTransport{Reader: io.NopCloser(strings.NewReader(strings.Join(lines, "\n") + "\n")), Writer: newLineWriter(io.Discard)}).Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	conn := &drainConn{Connection: inner, pending: map[jsonrpc.ID]*request{}}
	for i, line := range want {
		got, err := conn.Read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		expected, err := jsonrpc.DecodeMessage([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, expected) {
			encoded, _ := jsonrpc.EncodeMessage(got)
			t.Fatalf("message %d is %s, want %s", i, encoded, line)
		}
		if i < 4 {
			ids = append(ids, got.(*jsonrpc.Request).ID)
		} else {
			conn.DropResponse(ids[i-4]) // as the SDK does once it has cancelled
		}
	}
}

// A cancellation the SDK cannot read cancels nothing, and does not stand in the way
// of the next one.
func TestCancellationAfterAMalformedOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testServer(func(ctx context.Context) { <-ctx.Done() })
		in, client := io.Pipe()
		done := make(chan error)
		go func() { done <- s.Serve(t.Context(), in, io.Discard) }()
		fmt.Fprintln(client, call(7, "tools/call", `"name":"list",`+modernMeta))
		synctest.Wait()
		fmt.Fprintln(client, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7,"reason":123}}`)
		synctest.Wait()
		fmt.Fprintln(client, cancelSeven)
		client.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

// The SDK ends the session on a message it cannot read, and gives no answer to a
// request whose ID is in use. The server refuses each itself, and goes on.
func TestMessageTheSDKCannotTakeIsRefused(t *testing.T) {
	ping := func(id string) string { return `{"jsonrpc":"2.0","id":` + id + `,"method":"ping"}` }
	deep := func(levels int) string {
		return call(7, "tools/call", `"name":"list","arguments":{"a":`+strings.Repeat("[", levels)+strings.Repeat("]", levels)+`}`)
	}
	for line, ids := range map[string][]string{
		`{"id":7,"method":"ping"}`:                 {"7"},
		`{"jsonrpc":"1.0","id":"s","method":"x"}`:  {"s"},
		`{"jsonrpc":"2.0","id":7,"method":5}`:      {"7"},
		`{"jsonrpc":"2.0","id":{},"method":"x"}`:   {"<nil>"},
		`{"jsonrpc":"2.0","id":true,"method":"x"}`: {"<nil>"},
		`{"jsonrpc":"2.0","id":5,"error":"x"}`:     {"<nil>"},
		`{"jsonrpc":"2.0","id":5,"result":{}}`:     nil,
		`{}`:                                       {"<nil>"},
		`5`:                                        {"<nil>"},
		`null`:                                     {"<nil>"},
		`[]`:                                       {"<nil>"},
		`[1,2]`:                                    {"<nil>"},
		`[null]`:                                   {"<nil>"},
		"[" + ping("7") + `,{"id":8,"method":"ping"},3]`: {"7", "8", "<nil>"},
		"[" + ping("7") + "," + ping("7") + "]":          {"7", "<nil>"},
		"[" + ping("7") + "," + ping("7.0") + "]":        {"7", "<nil>"},
		deep(maxNesting):               {"7"},
		deep(1001):                     {"7"},
		deep(20_000):                   {"<nil>"},
		"[" + deep(maxNesting-2) + "]": {"7"},
		"[" + call(7, "tools/call", `"name":"list",`+modernMeta+`,"_meta":{}`) + "]": {"7"},
		call(7, "tools/call", `"name":"list",`+modernMeta+`,"_meta":{}`):             {"7"},
		`{"jsonrpc":"2.0","method":"x","method":"notifications/cancelled"}`:          nil,
	} {
		answers, err := serve(t, testServer(func(context.Context) { t.Errorf("%.80s: a call ran", line) }), oldSession, line, ping("99"))
		if err != nil || result(answers["99"]) == nil {
			t.Errorf("%.80s: the session did not go on: %v", line, err)
		}
		if len(answers) != len(ids)+2 {
			t.Errorf("%.80s: answered with %.300v", line, answers)
		}
		for _, id := range ids {
			if problem, _ := answers[id]["error"].(map[string]any); problem["code"] != -32600.0 {
				t.Errorf("%.80s: %s is answered with %.200v", line, id, answers[id])
			}
		}
	}
	if answers, err := serve(t, testServer(none), oldSession, deep(maxNesting-3)); err != nil || result(answers["7"]) == nil {
		t.Errorf("a message at the limit is refused: %.200v, %v", answers["7"], err)
	}
}

// A request under an ID that waits is refused, alone or in a batch, and the one that
// has the ID keeps its answer. Once that is out the ID is free.
func TestIDInUseIsRefused(t *testing.T) {
	seven, eight := call(7, "tools/call", `"name":"list"`), call(8, "tools/call", `"name":"list"`)
	for name, lines := range map[string][2]string{
		"alone":                {seven, seven},
		"then in a batch":      {seven, "[" + eight + "," + seven + "]"},
		"in a batch, then not": {"[" + seven + "," + eight + "]", seven},
		"in two batches":       {"[" + seven + "]", "[" + eight + "," + seven + "]"},
	} {
		synctest.Test(t, func(t *testing.T) {
			in, client := io.Pipe()
			back, out := io.Pipe()
			done := make(chan error)
			go func() {
				done <- testServer(func(context.Context) { time.Sleep(time.Minute) }).Serve(t.Context(), in, out)
				out.Close()
			}()
			scan := bufio.NewScanner(back)
			send := func(line string) string {
				fmt.Fprintln(client, line)
				scan.Scan()
				return scan.Text()
			}
			send(oldSession)
			fmt.Fprintln(client, lines[0])
			got := send(lines[1])
			if strings.HasPrefix(lines[1], "[") { // the call beside it is refused by its own ID
				if !strings.Contains(got, `"id": 8`) || !strings.Contains(got, "-32600") {
					t.Errorf("%s: the call beside the second is answered with %.200s", name, got)
				}
				scan.Scan()
				got = scan.Text()
			}
			if !strings.Contains(got, `"id": null`) || !strings.Contains(got, "-32600") {
				t.Errorf("%s: the second is answered with %.200s", name, got)
			}
			scan.Scan()
			if got := scan.Text(); !strings.Contains(got, `"id":7`) || !strings.Contains(got, `"result"`) {
				t.Errorf("%s: the first is answered with %.200s", name, got)
			}
			if got := send(seven); !strings.Contains(got, `"id":7`) || !strings.Contains(got, `"result"`) {
				t.Errorf("%s: a third, once the ID is free, is answered with %.200s", name, got)
			}
			client.Close()
			if err := <-done; err != nil {
				t.Errorf("%s: %v", name, err)
			}
		})
	}
}

// Whatever a request is refused for, the refusal has no ID that would read as the
// answer to another.
func TestRefusalDoesNotTakeAnIDInUse(t *testing.T) {
	seven := call(7, "tools/call", `"name":"list",`+modernMeta)
	long := strings.Repeat("x", MaxMessage)
	for name, line := range map[string]string{
		"no version":       `{"id":7,"method":"ping"}`,
		"as a float":       `{"id":7.0,"method":"ping"}`,
		"deep":             `{"jsonrpc":"2.0","id":7,"method":"ping","params":` + strings.Repeat("[", 600) + strings.Repeat("]", 600) + `}`,
		"a key twice":      `{"jsonrpc":"2.0","id":7,"method":"ping","method":"ping"}`,
		"a batch":          "[" + seven + "]",
		"long":             call(7, "ping", `"a":"`+long+`"`),
		"long, as a float": `{"jsonrpc":"2.0","id":7.0,"method":"` + long + `"}`,
	} {
		synctest.Test(t, func(t *testing.T) {
			answers, err := serve(t, testServer(func(context.Context) { time.Sleep(time.Minute) }), seven, line)
			if problem, _ := answers["<nil>"]["error"].(map[string]any); err != nil || problem["code"] != -32600.0 {
				t.Errorf("%s: refused with %.200v, %v", name, answers, err)
			}
			if len(answers) != 2 || result(answers["7"]) == nil {
				t.Errorf("%s: the request that has the ID is answered with %.200v", name, answers["7"])
			}
		})
	}
}

// A refusal that is not yet written has its ID in use, and once it is out the ID is free.
func TestRefusalKeepsItsIDUntilItIsWritten(t *testing.T) {
	seven := call(7, "tools/call", `"name":"list",`+modernMeta)
	for name, refused := range map[string]string{
		"no version": `{"id":7,"method":"ping"}`,
		"a batch":    "[" + seven + "]",
		"long":       call(7, "ping", `"a":"`+strings.Repeat("x", MaxMessage)+`"`),
	} {
		synctest.Test(t, func(t *testing.T) {
			in, client := io.Pipe()
			back, out := io.Pipe()
			done := make(chan error)
			go func() {
				done <- testServer(none).Serve(t.Context(), in, out)
				out.Close()
			}()
			for _, line := range []string{call(1, "ping", modernMeta), refused, seven} { // the first answer blocks the output
				fmt.Fprintln(client, line)
				synctest.Wait()
			}
			var answers []string
			go func() {
				for scan := bufio.NewScanner(back); scan.Scan(); {
					answers = append(answers, scan.Text())
				}
			}()
			synctest.Wait()
			if len(answers) != 3 || !strings.Contains(answers[1], `"id": 7`) || !strings.Contains(answers[2], `"id": null`) {
				t.Errorf("%s: answered with %.600v", name, answers)
			}
			fmt.Fprintln(client, seven)
			client.Close()
			if err := <-done; err != nil {
				t.Errorf("%s: %v", name, err)
			}
			synctest.Wait()
			if last := answers[len(answers)-1]; !strings.Contains(last, `"id":7`) || !strings.Contains(last, `"result"`) {
				t.Errorf("%s: once the refusal is out, its ID gets %.300s", name, last)
			}
		})
	}
}

// The answers of a batch go out together, so until then each of its IDs is in use, that
// of a call past the limit included.
func TestBatchKeepsItsIDsUntilItIsAnswered(t *testing.T) {
	for name, full := range map[string]bool{"a finished call": false, "a refused call": true} {
		synctest.Test(t, func(t *testing.T) {
			release := make(chan struct{})
			in, client := io.Pipe()
			back, out := io.Pipe()
			done := make(chan error)
			go func() {
				done <- testServer(func(context.Context) { <-release }).Serve(t.Context(), in, out)
				out.Close()
			}()
			var answers []string
			go func() {
				for scan := bufio.NewScanner(back); scan.Scan(); {
					answers = append(answers, scan.Text())
				}
			}()
			send := func(line string) {
				fmt.Fprintln(client, line)
				synctest.Wait()
				time.Sleep(time.Second)
			}
			send(oldSession)
			if full {
				for i := range maxWaiting - 1 {
					send(call(100+i, "tools/call", `"name":"list"`))
				}
			}
			ping := call(8, "ping", "")
			send("[" + call(7, "tools/call", `"name":"list"`) + "," + ping + "]")
			for _, again := range []string{ping, "[" + ping + "]"} {
				before := len(answers)
				send(again)
				if len(answers) != before+1 || !strings.Contains(answers[before], `"id": null`) {
					t.Errorf("%s: %s is answered with %.300v", name, again, answers[before:])
				}
			}
			close(release)
			synctest.Wait()
			before := len(answers)
			send("[" + ping + "]")
			if len(answers) != before+1 || !strings.HasPrefix(answers[before], `[{"jsonrpc":"2.0","id":8,"result"`) {
				t.Errorf("%s: once the batch is answered, its ID gets %.300v", name, answers[before:])
			}
			client.Close()
			if err := <-done; err != nil {
				t.Errorf("%s: %v", name, err)
			}
		})
	}
}

// A number no float holds is valid JSON. Its message reaches the tool, and does
// not hide the version of the request.
func TestNumberOutOfRangeKeepsTheSession(t *testing.T) {
	huge := `"arguments":{"limit":1e400},`
	answers, err := serve(t, testServer(none),
		call(7, "tools/call", `"name":"list",`+huge+modernMeta),
		"["+call(8, "tools/call", `"name":"list",`+huge+modernMeta)+"]",
		call(9, "tools/call", `"name":"list",`+modernMeta))
	if err != nil {
		t.Fatal(err)
	}
	if result(answers["7"]) == nil || answers["8"]["error"] == nil || result(answers["9"]) == nil {
		t.Errorf("answered with %v", answers)
	}
	params, err := canon.DecodeOrderedJSON([]byte("{" + huge + modernMeta + "}"))
	if err != nil || versionIn(params) != anyOutputSince {
		t.Errorf("the version reads as %q: %v", versionIn(params), err)
	}
}

// Lists are built one at a time, since each reads the schema.
func TestListsAreBuiltOneAtATime(t *testing.T) {
	s := testServer(none)
	tools := s.Tools
	var now, most atomic.Int32
	s.Tools = func() []Tool {
		most.Store(max(most.Load(), now.Add(1)))
		time.Sleep(time.Millisecond)
		now.Add(-1)
		return tools()
	}
	var lines []string
	for i := range 20 {
		lines = append(lines, call(i, "tools/list", modernMeta))
	}
	if _, err := serve(t, s, lines...); err != nil || most.Load() != 1 {
		t.Errorf("%d lists were built at once: %v", most.Load(), err)
	}
}
