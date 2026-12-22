package mcpserve

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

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
		"2026-07-28 beside odd arguments":       {nil, `,"arguments":{"a":1e400,"b":1,"b":2},` + modernMeta, false},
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

// hello opens a session on an older version.
func hello(version string) string {
	return call(1, "initialize", `"protocolVersion":"`+version+`","capabilities":{},"clientInfo":{"name":"t","version":"0"}`)
}

func code(msg map[string]any) any {
	problem, _ := msg["error"].(map[string]any)
	return problem["code"]
}

// A batch is refused whatever version the session is on, and the session goes on.
func TestBatchIsRefused(t *testing.T) {
	for _, version := range []string{"2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25", "2026-07-28"} {
		s := testServer(func(context.Context) { t.Errorf("%s: a call of the batch ran", version) })
		answers, err := serve(t, s, hello(version), `{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			"["+call(7, "tools/call", `"name":"list"`)+","+call(8, "tools/call", `"name":"list"`)+"]",
			"[]",
			call(9, "tools/call", `"name":"object"`))
		if err != nil || len(answers) != 3 || code(answers["<nil>"]) != -32600.0 || result(answers["9"]) == nil {
			t.Errorf("%s: %v, %v", version, answers, err)
		}
	}
}

// The SDK would end the session on each of these lines, or leave the call in it
// without an answer.
func TestLineTheSDKCannotTakeIsRefused(t *testing.T) {
	deep := func(levels int) string {
		return call(7, "tools/call", `"name":"object","arguments":{"a":`+strings.Repeat("[", levels)+strings.Repeat("]", levels)+`}`)
	}
	seven := call(7, "tools/call", `"name":"list"`)
	for line, want := range map[string]struct {
		id   string
		code float64
	}{
		`{bad`:                                   {"<nil>", -32700},
		seven + seven:                            {"<nil>", -32700},
		seven + "\r" + seven:                     {"<nil>", -32700},
		strings.Replace(seven, ",", ",\n", 1):    {"<nil>", -32700},
		deep(20_000):                             {"<nil>", -32700},
		deep(1001):                               {"7", -32600},
		`{"id":7,"method":"ping"}`:               {"7", -32600},
		`{"jsonrpc":"1.0","id":"s","method":5}`:  {"s", -32600},
		`{"jsonrpc":"2.0","id":{},"method":"x"}`: {"<nil>", -32600},
		`{}`:                                     {"<nil>", -32600},
		`null`:                                   {"<nil>", -32600},
	} {
		answers, err := serve(t, testServer(func(context.Context) { t.Errorf("%.80s: a call ran", line) }), hello("2025-11-25"), line, call(9, "ping", ""))
		if err != nil || len(answers) != 3 || result(answers["9"]) == nil {
			t.Errorf("%.80s: the session did not go on: %.300v, %v", line, answers, err)
		}
		if got := code(answers[want.id]); got != want.code {
			t.Errorf("%.80s: refused with %v, want %v: %.300v", line, got, want.code, answers)
		}
	}
	if answers, err := serve(t, testServer(none), hello("2025-11-25"), deep(900)); err != nil || result(answers["7"]) == nil {
		t.Errorf("a call of 900 levels: %.300v, %v", answers["7"], err)
	}
}

// White space around a message, blank lines and a missing last newline change
// nothing, and a line may be longer than one read.
func TestLinesAreReadWhole(t *testing.T) {
	long := call(7, "tools/call", `"name":"object","arguments":{"a":"`+strings.Repeat("x", 1<<20)+`"},`+modernMeta)
	var out strings.Builder
	in := long + " \t\r\n \n\n " + call(8, "tools/list", modernMeta) + "\r\n" + call(9, "tools/list", modernMeta)
	err := testServer(none).Serve(t.Context(), strings.NewReader(in), &out)
	if got := strings.Count(out.String(), `"result"`); err != nil || got != 3 || strings.Contains(out.String(), `"error"`) {
		t.Errorf("%d of 3 messages were answered: %.300s, %v", got, out.String(), err)
	}
}

// A request under an ID that waits is refused, and the first one keeps its answer.
func TestIDInUseIsRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slow := testServer(func(context.Context) { time.Sleep(time.Minute) })
		line := call(7, "tools/call", `"name":"list",`+modernMeta)
		answers, err := serve(t, slow, line, line)
		if err != nil || result(answers["7"])["structuredContent"] == nil || code(answers["<nil>"]) != -32600.0 {
			t.Errorf("%v, %v", answers, err)
		}
	})
}

// A subscription is acknowledged with a notification, which is written beside the
// answers to other calls. Each call still gets one answer.
func TestSubscriptionsBetweenCalls(t *testing.T) {
	const lines = 300
	in := []string{}
	for id := range lines {
		if id%2 == 0 {
			in = append(in, call(id, "subscriptions/listen", `"notifications":{},`+modernMeta))
		} else {
			in = append(in, call(id, "tools/call", `"name":"object",`+modernMeta))
		}
	}
	var out strings.Builder
	if err := testServer(none).Serve(t.Context(), strings.NewReader(strings.Join(in, "\n")), &out); err != nil {
		t.Fatal(err)
	}
	for id := range lines {
		if got := strings.Count(out.String(), fmt.Sprintf(`"id":%d,`, id)); got != 1 {
			t.Errorf("request %d has %d answers", id, got)
		}
	}
}

// A server whose client does not read stops when it is told to, whether an answer
// or a refusal waits to be written.
func TestStoppingWhileTheClientDoesNotRead(t *testing.T) {
	for name, line := range map[string]string{"an answer": call(7, "tools/list", modernMeta), "a refusal": "{bad"} {
		synctest.Test(t, func(t *testing.T) {
			in, client := io.Pipe()
			back, out := io.Pipe() // never read
			ctx, stop := context.WithCancel(t.Context())
			done := make(chan error)
			go func() { done <- testServer(none).Serve(ctx, in, out) }()
			fmt.Fprintln(client, line)
			synctest.Wait()
			stop()
			if err := <-done; err != nil {
				t.Errorf("%s: %v", name, err)
			}
			back.Close()
			in.Close()
		})
	}
}
