package feishu

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestAskQuestionRequesterMention(t *testing.T) {
	const requester = "ou_requester"
	const topic = "feishu:oc_group:root:om_root"
	for _, tc := range []struct {
		name        string
		options     map[string]any
		sessionKey  string
		requesterID string
		wantMention bool
	}{
		{"enabled topic", map[string]any{"ask_question_mention_requester": true}, topic, requester, true},
		{"off by default", nil, topic, requester, false},
		{"group main chat", map[string]any{"ask_question_mention_requester": true}, "feishu:oc_group:ou_requester", requester, false},
		{"private chat", map[string]any{"ask_question_mention_requester": true}, "feishu:oc_private:ou_requester", requester, false},
		{"post outside topic", map[string]any{"ask_question_mention_requester": true, "reply_to_trigger": false}, topic, requester, false},
		{"thread isolation disabled", map[string]any{"ask_question_mention_requester": true, "thread_isolation": false}, topic, requester, false},
		{"no requester", map[string]any{"ask_question_mention_requester": true}, topic, "", false},
		{"invalid requester", map[string]any{"ask_question_mention_requester": true}, topic, "ou_bad></at><at id=all", false},
		{"no broadcast", map[string]any{"ask_question_mention_requester": true}, topic, "all", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := map[string]any{"app_id": "cli_test", "app_secret": "secret", "thread_isolation": true}
			for k, v := range tc.options {
				opts[k] = v
			}
			p, err := newPlatform("feishu", "https://open.feishu.cn", opts)
			if err != nil {
				t.Fatal(err)
			}
			card := core.NewCard().Title("Question", "blue").
				Markdown("Choose a runtime").
				Buttons(core.CardButton{Text: "Go", Value: "askq:0:1"}).Build()
			card.QuestionRequesterID = tc.requesterID
			original := renderCard(card, tc.sessionKey)
			rendered := p.(*interactivePlatform).renderOutgoingCard(card, replyContext{
				chatID: "oc_group", messageID: "om_message", sessionKey: tc.sessionKey,
			})
			if !tc.wantMention {
				if rendered != original {
					t.Fatalf("unexpected change to card: %s", rendered)
				}
				return
			}
			var payload struct {
				Elements []testCardElement `json:"elements"`
			}
			if err := json.Unmarshal([]byte(rendered), &payload); err != nil {
				t.Fatal(err)
			}
			if len(payload.Elements) != 3 || payload.Elements[0].Tag != "markdown" ||
				payload.Elements[0].Content != "<at id=ou_requester></at>" {
				t.Fatalf("card must begin with a native mention: %s", rendered)
			}
			if !strings.Contains(rendered, "askq:0:1") || renderCard(card, tc.sessionKey) != original {
				t.Fatal("mention must preserve the action and the source card")
			}
		})
	}
}
