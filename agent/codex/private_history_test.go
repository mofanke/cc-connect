package codex

import (
	"strings"
	"testing"
)

func TestPrivateSessionHistory_SeparatesConversationAndActivity(t *testing.T) {
	transcript := strings.Join([]string{
		`{"type":"response_item","payload":{"role":"user","content":[{"type":"input_text","text":"Original request"}]}}`,
		`{"type":"response_item","payload":{"role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"Intermediate update"}]}}`,
		`{"type":"response_item","payload":{"role":"assistant","phase":"analysis","content":[{"type":"output_text","text":"Hidden analysis"}]}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"read_file","arguments":"private arguments"}}`,
		`{"type":"response_item","payload":{"role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"Final reply"}]}}`,
		`{"type":"response_item","payload":{"role":"assistant","content":[{"type":"output_text","text":"Legacy reply without a phase"}]}}`,
	}, "\n")
	chat, err := scanSessionHistory(strings.NewReader(transcript), 5, nil, "chat")
	if err != nil || len(chat) != 3 || chat[0].Content != "Original request" || chat[1].Content != "Final reply" || chat[2].Content != "Legacy reply without a phase" {
		t.Fatalf("chat = %+v, err = %v", chat, err)
	}
	activity, err := scanSessionHistory(strings.NewReader(transcript), 15, nil, "activity")
	if err != nil || len(activity) != 2 || activity[0].Content != "Intermediate update" || activity[1].Content != "read_file" {
		t.Fatalf("activity = %+v, err = %v", activity, err)
	}
}
