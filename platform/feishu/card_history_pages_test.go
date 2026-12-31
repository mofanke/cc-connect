package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	lark "github.com/larksuite/oapi-sdk-go/v3"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func longHistoryCard() (*core.Card, string) {
	body := strings.Repeat("🧪测试 <>& \"记录\"\n", 3800) + "最后一条消息"
	card := core.NewCard().Title("原会话", "turquoise").Note("已切换").
		PaginatedMarkdown(body).Buttons(core.DefaultBtn("更多历史", "nav:/switch h reference")).Build()
	return card, body
}

func TestHistoryCardPages_UsesSerializedBudgetAndPreservesHistory(t *testing.T) {
	card, body := longHistoryCard()
	const key = "feishu:oc_history:ou_owner"
	pages, err := historyCardPages(card, key)
	if err != nil || len(pages) < 2 {
		t.Fatalf("pages = %d, err = %v", len(pages), err)
	}
	var rebuilt []string
	for index, page := range pages {
		if size := len(renderCard(page, key)); size > historyCardJSONBudget {
			t.Errorf("page %d renders to %d bytes", index+1, size)
		}
		if page.HasButtons() != (index == 0) {
			t.Errorf("page %d has incorrect navigation state", index+1)
		}
		if tail := fmt.Sprintf("(%d/%d)", index+1, len(pages)); !strings.HasSuffix(page.Header.Title, tail) {
			t.Errorf("page %d title = %q", index+1, page.Header.Title)
		}
		for _, item := range page.Elements {
			if md, ok := item.(core.CardMarkdown); ok {
				rebuilt = append(rebuilt, md.Content)
			}
		}
	}
	if got := strings.Join(rebuilt, "\n"); got != body {
		t.Fatalf("history changed across pages: got %d bytes, want %d", len(got), len(body))
	}
	short := core.NewCard().PaginatedMarkdown("short history").Build()
	single, err := historyCardPages(short, key)
	if err != nil || len(single) != 1 || single[0] != short {
		t.Fatalf("short history should use a single card: %v %v", single, err)
	}
}

func TestHistoryCardDelivery_SendsContinuationToOriginalChat(t *testing.T) {
	card, _ := longHistoryCard()
	const key = "feishu:oc_history:ou_owner"
	pages, err := historyCardPages(card, key)
	if err != nil || len(pages) < 2 {
		t.Fatalf("pages = %d, err = %v", len(pages), err)
	}
	type delivery struct {
		method, path, receiver, body string
	}
	deliveries := make(chan delivery, len(pages)*2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			_, _ = w.Write([]byte(`{"code":0,"expire":7200,"tenant_access_token":"test"}`))
			return
		}
		var payload struct {
			ReceiveID string `json:"receive_id"`
			Content   string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		deliveries <- delivery{r.Method, r.URL.Path, payload.ReceiveID, payload.Content}
		_, _ = w.Write([]byte(`{"code":0,"data":{"message_id":"om_result"}}`))
	}))
	defer srv.Close()
	client := lark.NewClient("cli_preview_test", "test", lark.WithOpenBaseUrl(srv.URL), lark.WithHttpClient(srv.Client()))
	p := &Platform{platformName: "feishu", allowFrom: "*", client: client}
	ip := &interactivePlatform{Platform: p}
	rc := replyContext{chatID: "oc_history", sessionKey: key}
	if err := ip.ReplyCard(context.Background(), rc, card); err != nil {
		t.Fatal(err)
	}
	assertDeliveries := func(clicked bool) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for i, page := range pages {
			select {
			case got := <-deliveries:
				if clicked && i == 0 {
					if got.method != http.MethodPatch || !strings.HasSuffix(got.path, "/om_clicked") {
						t.Fatalf("first page should patch the clicked card: %s %s", got.method, got.path)
					}
				} else if got.method != http.MethodPost || got.receiver != rc.chatID {
					t.Fatalf("page %d should go to the original chat: %s %s", i+1, got.method, got.receiver)
				}
				if got.body != renderCard(page, key) {
					t.Fatalf("page %d was sent out of order or rewritten", i+1)
				}
			case <-deadline:
				t.Fatalf("page %d was not delivered", i+1)
			}
		}
	}
	assertDeliveries(false)

	p.SetUserAwareCardNavigationHandler(func(_, _, _ string) *core.Card { return card })
	event := &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "ou_owner"},
		Context:  &callback.Context{OpenChatID: rc.chatID, OpenMessageID: "om_clicked"},
		Action:   &callback.CallBackAction{Value: map[string]any{"action": "nav:/switch h reference", "session_key": key}},
	}}
	if _, err := p.onCardAction(event); err != nil {
		t.Fatal(err)
	}
	assertDeliveries(true)
}
