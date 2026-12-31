package feishu

import (
	"context"
	"fmt"
	"log/slog"
	"unicode/utf8"

	"github.com/chenhg5/cc-connect/core"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

// Leave space for the message envelope and other delivery metadata.
const historyCardJSONBudget = maxRichCardJSONBytes - 2000

func historyCardPages(card *core.Card, sessionKey string) ([]*core.Card, error) {
	if card == nil || !card.PaginateMarkdown || len(renderCard(card, sessionKey)) <= historyCardJSONBudget {
		return []*core.Card{card}, nil
	}
	for i, elem := range card.Elements {
		body, ok := elem.(core.CardMarkdown)
		if !ok {
			continue
		}
		return splitHistoryCardBody(card, i, body.Content, sessionKey)
	}
	return nil, fmt.Errorf("feishu: paginated card has no markdown body")
}

func splitHistoryCardBody(card *core.Card, bodyIndex int, body, sessionKey string) ([]*core.Card, error) {
	for limit := min(utf8.RuneCountInString(body), historyCardJSONBudget); limit > 0; limit /= 2 {
		parts := core.SplitMessageCodeFenceAware(body, limit)
		pages := make([]*core.Card, 0, len(parts))
		for i, part := range parts {
			markdown := core.CardMarkdown{Content: part}
			page := &core.Card{Header: card.Header, Elements: []core.CardElement{markdown}}
			if page.Header != nil {
				header := *page.Header
				header.Title = fmt.Sprintf("%s (%d/%d)", header.Title, i+1, len(parts))
				page.Header = &header
			}
			if i == 0 {
				page.Elements = append([]core.CardElement(nil), card.Elements...)
				page.Elements[bodyIndex] = markdown
			}
			if len(renderCard(page, sessionKey)) > historyCardJSONBudget {
				break
			}
			pages = append(pages, page)
		}
		if len(pages) == len(parts) {
			return pages, nil
		}
	}
	return nil, fmt.Errorf("feishu: history cards could not fit within the card size budget")
}

// finishHistoryCardAction patches the exact message that was clicked, then
// sends the remaining pages to the same authenticated chat.
func (p *Platform) finishHistoryCardAction(rc replyContext, pages []*core.Card) {
	platform := &interactivePlatform{Platform: p}
	if err := platform.refreshCardMessage(context.Background(), rc.messageID, rc.sessionKey, pages[0]); err != nil {
		slog.Warn(p.tag()+": update history card failed", "error", err)
		return
	}
	for _, page := range pages[1:] {
		if err := p.createMessage(context.Background(), rc.chatID, rc.receiveIDType, larkim.MsgTypeInteractive,
			renderCard(page, rc.sessionKey), "send history card"); err != nil {
			slog.Warn(p.tag()+": send continuation history card failed", "error", err)
			return
		}
	}
}
