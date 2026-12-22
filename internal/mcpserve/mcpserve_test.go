package mcpserve

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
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

// A subscription is answered only when the connection ends, so the end of
// input must not wait for it.
func TestSubscriptionDoesNotHoldTheServerOpen(t *testing.T) {
	done := make(chan error)
	go func() {
		_, err := serve(t, testServer(none), call(1, "subscriptions/listen", `"notifications":{},`+modernMeta))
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
	for _, version := range []string{"2024-11-05", "2025-06-18", "2025-11-25"} {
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
		hello := ask(call(1, "initialize", `"protocolVersion":"`+version+`","capabilities":{},"clientInfo":{"name":"t","version":"0"}`))
		if hello["protocolVersion"] != version {
			t.Errorf("%s was negotiated as %v", version, hello["protocolVersion"])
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
