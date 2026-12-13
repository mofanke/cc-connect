package core

import (
	"strings"
	"testing"
)

func TestCmdUsage_GroupedReportIncludesAllModelQuotas(t *testing.T) {
	report := &UsageReport{Provider: "quota-provider", Grouped: true, Buckets: []UsageBucket{
		{Name: "Group A", Windows: []UsageWindow{{UsedPercent: 10, WindowSeconds: 18000}, {UsedPercent: 6, WindowSeconds: 604800}}},
		{Name: "Group B", Windows: []UsageWindow{{UsedPercent: 0, WindowSeconds: 18000}, {UsedPercent: 0, WindowSeconds: 604800}}},
	}}
	for _, cards := range []bool{false, true} {
		t.Run(map[bool]string{false: "text", true: "card"}[cards], func(t *testing.T) {
			plain := &stubPlatformEngine{n: "plain"}
			var platform Platform = plain
			card := &stubCardPlatform{stubPlatformEngine: stubPlatformEngine{n: "card"}}
			if cards {
				platform = card
			}
			e := NewEngine("test", &stubUsageAgent{report: report}, []Platform{platform}, "", LangChinese)
			e.handleCommand(platform, &Message{SessionKey: "test:usage", ReplyCtx: "ctx"}, "/usage")
			var text string
			if cards {
				if len(card.repliedCards) != 1 {
					t.Fatal("expected usage card")
				}
				text = card.repliedCards[0].RenderText()
			} else {
				if len(plain.sent) != 1 {
					t.Fatal("expected usage text")
				}
				text = plain.sent[0]
			}
			for _, want := range []string{"Group A", "Group B", "剩余：90%", "剩余：94%", "剩余：100%"} {
				if !strings.Contains(text, want) {
					t.Fatalf("missing quota %q in %q", want, text)
				}
			}
			if strings.Count(text, "5小时限额") != 2 || strings.Count(text, "7日限额") != 2 {
				t.Fatal("both windows must be displayed for each group")
			}
		})
	}
}
