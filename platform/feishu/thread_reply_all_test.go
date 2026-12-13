package feishu

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/chenhg5/cc-connect/core"
)

func newThreadReplyTestPlatform(botOpenID string, threadIsolation, threadReplyAll bool) (*Platform, chan *core.Message) {
	received := make(chan *core.Message, 8)
	p := &Platform{
		platformName:    "feishu",
		botOpenID:       botOpenID,
		allowFrom:       "*",
		allowChat:       "*",
		threadIsolation: threadIsolation,
		threadReplyAll:  threadReplyAll,
		dedup:           &core.MessageDedup{},
		handler: func(_ core.Platform, msg *core.Message) {
			received <- msg
		},
	}
	p.userNameCache.Store("ou_user1", "User1")
	p.chatNameCache.Store("oc_g1", "Group1")
	return p, received
}

func makeGroupTextEvent(chatID, msgID, rootID, senderID, senderType, text string, mentions []*larkim.MentionEvent) *larkim.P2MessageReceiveV1 {
	chatType := "group"
	msgType := "text"
	content := `{"text":"` + text + `"}`
	msg := &larkim.EventMessage{
		ChatId:      &chatID,
		ChatType:    &chatType,
		MessageId:   &msgID,
		MessageType: &msgType,
		Content:     &content,
		Mentions:    mentions,
	}
	if rootID != "" {
		msg.RootId = &rootID
		threadID := "omt_" + rootID
		msg.ThreadId = &threadID
	}
	sender := &larkim.EventSender{
		SenderId: &larkim.UserId{OpenId: &senderID},
	}
	if senderType != "" {
		sender.SenderType = &senderType
	}
	return &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Message: msg,
			Sender:  sender,
		},
	}
}

func mentionOf(key, openID, name string) *larkim.MentionEvent {
	return &larkim.MentionEvent{
		Key:  &key,
		Name: &name,
		Id:   &larkim.UserId{OpenId: &openID},
	}
}

func expectMessage(t *testing.T, ch <-chan *core.Message, wantContent string) *core.Message {
	t.Helper()
	select {
	case msg := <-ch:
		if wantContent != "" && msg.Content != wantContent {
			t.Fatalf("content = %q, want %q", msg.Content, wantContent)
		}
		return msg
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for message %q", wantContent)
		return nil
	}
}

func expectNoMessage(t *testing.T, ch <-chan *core.Message) {
	t.Helper()
	select {
	case msg := <-ch:
		t.Fatalf("unexpected message delivered: %+v", msg)
	case <-time.After(80 * time.Millisecond):
	}
}

func TestThreadReplyAll_MultiBotGroupIsolation(t *testing.T) {
	botA, chA := newThreadReplyTestPlatform("ou_bot_a", true, true)
	botB, chB := newThreadReplyTestPlatform("ou_bot_b", true, true)

	// 1. Main channel message without @mention is ignored by both bots.
	mainNoMention := makeGroupTextEvent("oc_g1", "om_m0", "", "ou_user1", "user", "hello all", nil)
	_ = botA.onMessage(context.Background(), mainNoMention)
	_ = botB.onMessage(context.Background(), mainNoMention)
	expectNoMessage(t, chA)
	expectNoMessage(t, chB)

	// 2. Main channel @BotA starts a thread rooted at om_root1; only BotA engages.
	startA := makeGroupTextEvent("oc_g1", "om_root1", "", "ou_user1", "user", "@_user_1 start task",
		[]*larkim.MentionEvent{mentionOf("@_user_1", "ou_bot_a", "BotA")})
	_ = botA.onMessage(context.Background(), startA)
	_ = botB.onMessage(context.Background(), startA)
	msg := expectMessage(t, chA, "start task")
	if msg.SessionKey != "feishu:oc_g1:root:om_root1" {
		t.Fatalf("sessionKey = %q, want feishu:oc_g1:root:om_root1", msg.SessionKey)
	}
	expectNoMessage(t, chB)

	// 3. Follow-up in om_root1 without @mention: BotA responds, BotB stays silent.
	followUp := makeGroupTextEvent("oc_g1", "om_f1", "om_root1", "ou_user1", "user", "continue please", nil)
	_ = botA.onMessage(context.Background(), followUp)
	_ = botB.onMessage(context.Background(), followUp)
	expectMessage(t, chA, "continue please")
	expectNoMessage(t, chB)

	// 4. Follow-up in om_root1 explicitly @mentioning BotB: BotA stays silent, BotB responds.
	mentionB := makeGroupTextEvent("oc_g1", "om_f2", "om_root1", "ou_user1", "user", "@_user_1 review this",
		[]*larkim.MentionEvent{mentionOf("@_user_1", "ou_bot_b", "BotB")})
	_ = botA.onMessage(context.Background(), mentionB)
	_ = botB.onMessage(context.Background(), mentionB)
	expectNoMessage(t, chA)
	expectMessage(t, chB, "review this")

	// 5. Bot-authored message (sender_type == "app") inside the active thread is ignored to prevent loops.
	fromBot := makeGroupTextEvent("oc_g1", "om_f3", "om_root1", "ou_bot_b", "app", "bot reply text", nil)
	_ = botA.onMessage(context.Background(), fromBot)
	expectNoMessage(t, chA)
}

func TestThreadReplyAll_DisabledStillRequiresMention(t *testing.T) {
	botA, chA := newThreadReplyTestPlatform("ou_bot_a", true, false)

	startA := makeGroupTextEvent("oc_g1", "om_root2", "", "ou_user1", "user", "@_user_1 hi",
		[]*larkim.MentionEvent{mentionOf("@_user_1", "ou_bot_a", "BotA")})
	_ = botA.onMessage(context.Background(), startA)
	expectMessage(t, chA, "hi")

	followUp := makeGroupTextEvent("oc_g1", "om_f4", "om_root2", "ou_user1", "user", "no mention", nil)
	_ = botA.onMessage(context.Background(), followUp)
	expectNoMessage(t, chA)
}

func TestThreadReplyAll_PersistsAcrossRestart(t *testing.T) {
	store := filepath.Join(t.TempDir(), "cli_test.json")
	bot1, ch1 := newThreadReplyTestPlatform("ou_bot_a", true, true)
	bot1.activeThreadsFile = store

	start := makeGroupTextEvent("oc_g1", "om_root_persist", "", "ou_user1", "user", "@_user_1 hello",
		[]*larkim.MentionEvent{mentionOf("@_user_1", "ou_bot_a", "BotA")})
	_ = bot1.onMessage(context.Background(), start)
	expectMessage(t, ch1, "hello")

	// Simulate restart: fresh Platform instance loading the same store.
	bot2, ch2 := newThreadReplyTestPlatform("ou_bot_a", true, true)
	bot2.activeThreadsFile = store
	bot2.loadActiveThreadSessions()

	followUp := makeGroupTextEvent("oc_g1", "om_f_after_restart", "om_root_persist", "ou_user1", "user", "/menu", nil)
	_ = bot2.onMessage(context.Background(), followUp)
	expectMessage(t, ch2, "/menu")
}
