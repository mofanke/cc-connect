package acp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func thinkingUpdate(kind, text string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"sessionId": "test-session-id",
		"update": map[string]any{
			"sessionUpdate": kind,
			"content":       map[string]string{"type": "text", "text": text},
		},
	})
	return b
}

// Regression: ACP reasoning deltas must not become one IM message per token.
func TestSession_ThinkingChunksDoNotSendPerTokenMessages(t *testing.T) {
	for _, kind := range []string{"reasoning_chunk", "agent_thinking_chunk", "agent_thought_chunk"} {
		t.Run(kind, func(t *testing.T) {
			s, _, _ := newTestSession(t, nil)
			for _, boundary := range []core.EventType{core.EventText, core.EventToolUse, core.EventPermissionRequest, core.EventResult, core.EventError} {
				for _, token := range []string{"I'll", " exclude", " it", " from", " the", " 测试。"} {
					s.onNotification("session/update", thinkingUpdate(kind, token))
				}
				if n := len(s.events); n != 0 {
					t.Fatalf("thinking deltas leaked %d per-token events before boundary %v", n, boundary)
				}
				s.emit(core.Event{Type: boundary})
				if n := len(s.events); n != 2 {
					t.Fatalf("got %d events, want one thinking message then boundary", n)
				}
				if ev := <-s.events; ev.Type != core.EventThinking || ev.Content != "I'll exclude it from the 测试。" || ev.SessionID != s.CurrentSessionID() {
					t.Fatalf("unexpected aggregated thinking: %+v", ev)
				}
				if ev := <-s.events; ev.Type != boundary {
					t.Fatalf("unexpected boundary: %+v", ev)
				}
			}
		})
	}
}

func TestSession_ThinkingChunksFlushOnPromptCompletion(t *testing.T) {
	s, wResp, rReq := newTestSession(t, nil)
	deadline := time.AfterFunc(3*time.Second, s.cancel)
	defer deadline.Stop()
	go func() {
		scanner := bufio.NewScanner(rReq)
		for scanner.Scan() {
			var req struct {
				ID json.RawMessage `json:"id"`
			}
			if json.Unmarshal(scanner.Bytes(), &req) != nil {
				return
			}
			for _, token := range []string{"First", " ", "thought."} {
				fmt.Fprintf(wResp, `{"jsonrpc":"2.0","method":"session/update","params":%s}`+"\n", thinkingUpdate("reasoning_chunk", token))
			}
			fmt.Fprintf(wResp, `{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}`+"\n", req.ID)
		}
	}()
	for i := 0; i < 2; i++ {
		if err := s.Send("continue", "msg", nil, nil); err != nil {
			t.Fatal(err)
		}
		if n := len(s.events); n != 2 {
			t.Fatalf("turn %d produced %d events, want thinking and result", i, n)
		}
		if ev := <-s.events; ev.Type != core.EventThinking || ev.Content != "First thought." {
			t.Fatalf("turn %d thinking = %+v", i, ev)
		}
		if ev := <-s.events; ev.Type != core.EventResult || !ev.Done {
			t.Fatalf("turn %d completion = %+v", i, ev)
		}
	}
}

func TestSession_ThinkingChunksPreserveStandalonePlansAndSuppressHistory(t *testing.T) {
	s, _, _ := newTestSession(t, nil)
	s.loadingHistory.Store(true)
	s.onNotification("session/update", thinkingUpdate("reasoning_chunk", "old thought"))
	s.loadingHistory.Store(false)
	s.onNotification("session/update", thinkingUpdate("reasoning_chunk", "live thought"))
	s.onNotification("session/update", json.RawMessage(`{"update":{"sessionUpdate":"plan","entries":[{"content":"Run tests"}]}}`))
	s.emit(core.Event{Type: core.EventResult})
	if n := len(s.events); n != 3 {
		t.Fatalf("got %d events, want live thought, standalone plan, result", n)
	}
	for _, want := range []string{"live thought", "Run tests"} {
		if ev := <-s.events; ev.Type != core.EventThinking || ev.Content != want {
			t.Fatalf("got %+v, want thinking %q", ev, want)
		}
	}
}
