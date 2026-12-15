package acp

import (
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func TestSession_OutOfTurnChunksPreserveMarkdownAndPath(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &acpSession{ctx: t.Context(), events: make(chan core.Event, 8)}
		for _, content := range []string{"**报", "告**： `/tmp/re", "port.md`"} {
			s.onNotification("session/update", backgroundTextUpdate(t, content))
			time.Sleep(3 * backgroundTextIdle / 4)
			synctest.Wait()
			select {
			case ev := <-s.Events():
				t.Fatalf("received a partial message before the stream went idle: %+v", ev)
			default:
			}
		}

		select {
		case ev := <-s.Events():
			if ev.Type != core.EventBackgroundText || ev.Content != "**报告**： `/tmp/report.md`" || ev.Done {
				t.Fatalf("want one complete background message, got %+v", ev)
			}
		case <-time.After(backgroundTextIdle):
			t.Fatal("timed out waiting for background message")
		}
	})
}

func backgroundTextUpdate(t *testing.T, content string) json.RawMessage {
	t.Helper()
	text, err := json.Marshal(content)
	if err != nil {
		t.Fatal(err)
	}
	return json.RawMessage(`{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":` + string(text) + `}}}`)
}

// A spontaneous single-chunk notification still reaches the user after the
// idle delay, even when the agent sends no other updates.
func TestSession_OutOfTurnSingleChunkIsDelivered(t *testing.T) {
	s, wResp, _ := newTestSession(t, nil)

	go func() {
		_, _ = wResp.Write([]byte(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session-id","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Compaction completed."}}}}` + "\n"))
	}()

	select {
	case ev := <-s.Events():
		if ev.Type != core.EventBackgroundText || ev.Content != "Compaction completed." || ev.Done {
			t.Fatalf("want complete background notification, got %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for background notification")
	}
}

// Text chunks of a foreground turn (prompt RPC in flight) must NOT get a
// synthetic EventResult — the turn's own result follows when the RPC
// returns.
func TestSession_InFlightTextGetsNoSyntheticResult(t *testing.T) {
	s, wResp, _ := newTestSession(t, nil)
	s.eventMu.Lock()
	s.promptInFlight = true
	s.eventMu.Unlock()

	go func() {
		_, _ = wResp.Write([]byte(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session-id","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"streamed chunk"}}}}` + "\n"))
	}()

	select {
	case ev := <-s.Events():
		if ev.Type != core.EventText {
			t.Fatalf("first event = %+v, want EventText", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for EventText")
	}

	select {
	case ev := <-s.Events():
		t.Fatalf("unexpected extra event while prompt in flight: %+v", ev)
	case <-time.After(300 * time.Millisecond):
	}
}

// Non-text out-of-turn updates (e.g. tool_call progress with no visible
// text) must not produce a synthetic result either.
func TestSession_OutOfTurnNonTextGetsNoSyntheticResult(t *testing.T) {
	s, wResp, _ := newTestSession(t, nil)

	go func() {
		_, _ = wResp.Write([]byte(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session-id","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc1","status":"in_progress"}}}` + "\n"))
	}()

	deadline := time.After(300 * time.Millisecond)
	for {
		select {
		case ev := <-s.Events():
			if ev.Type == core.EventResult || ev.Type == core.EventBackgroundText {
				t.Fatalf("unexpected background completion: %+v", ev)
			}
			// tool_call_update legitimately maps to a progress event; keep
			// watching for a wrongly-appended EventResult.
		case <-deadline:
			return
		}
	}
}
