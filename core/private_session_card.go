package core

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
)

type privateSessionHistoryProvider interface {
	PrivateSessionHistory(context.Context, string, int, bool) ([]HistoryEntry, error)
}

// A ticket binds confirmation to the same writer and set of affected sessions.
type privateSessionWriterControl interface {
	PrivateSessionWriterImpact(string) (ticket string, affected int, err error)
	StopPrivateSessionWriter(context.Context, string, string) error
}

func (e *Engine) privateSessionText(agent Agent, sessions *SessionManager, key, id string, limit, excerpt int, activity bool) string {
	var entries []HistoryEntry
	var err error
	switch localID, local := strings.CutPrefix(id, localSessionPrefix); {
	case local && !activity:
		for _, session := range sessions.ListSessions(key) {
			if session.ID == localID {
				entries = session.GetHistory(limit)
				break
			}
		}
	case !local:
		if provider, ok := agent.(privateSessionHistoryProvider); ok {
			entries, err = provider.PrivateSessionHistory(e.ctx, id, limit, activity)
		} else if provider, ok := agent.(HistoryProvider); ok && !activity {
			entries, err = provider.GetSessionHistory(e.ctx, id, limit)
		}
	}
	if err != nil {
		slog.Warn("read private session preview", "error", err)
		return e.i18n.T(MsgHistoryReadFailed)
	}
	if len(entries) == 0 {
		return e.i18n.T(MsgHistoryEmpty)
	}
	var out strings.Builder
	for _, entry := range entries {
		icon := "👤"
		switch entry.Role {
		case "assistant":
			icon = "🤖"
		case "tool":
			icon = "🛠"
		}
		fmt.Fprintf(&out, "%s  %s\n%s\n\n", icon, entry.Timestamp.Format("15:04"), truncateHistoryEntry(entry.Content, excerpt))
	}
	return out.String()
}

func (e *Engine) privateSessionCard(agent Agent, sessions *SessionManager, key string, entry AgentSessionInfo, action, ticket string) *Card {
	const previewAction = "nav:/switch p "
	ref := sessionPickerQuery(sessions, entry.ID)
	back := DefaultBtn(e.i18n.T(MsgCardBack), "nav:/list")
	name := sessions.GetSessionName(entry.ID)
	if name == "" {
		name = entry.Summary
	}
	if name == "" {
		name = e.i18n.T(MsgListEmptySummary)
	}

	card := NewCard().Title(truncateHistoryEntry(name, 60), "turquoise")
	if action == "h" {
		return card.PaginatedMarkdown(e.privateSessionText(agent, sessions, key, entry.ID, 20, 0, false)).
			Buttons(DefaultBtn(e.i18n.T(MsgCardBack), previewAction+ref)).Build()
	}
	if action == "p" || action == "a" {
		if action == "a" {
			return card.PaginatedMarkdown(e.privateSessionText(agent, sessions, key, entry.ID, 15, 0, true)).
				Buttons(DefaultBtn(e.i18n.T(MsgCardBack), previewAction+ref)).Build()
		}
		return card.Note(entry.ModifiedAt.Format("01-02 15:04")).
			Markdown(e.privateSessionText(agent, sessions, key, entry.ID, 5, 240, false)).
			Buttons(PrimaryBtn(e.i18n.T(MsgPrivateSessionSelect), "act:/switch s "+ref),
				DefaultBtn(e.i18n.T(MsgPrivateSessionActivity), "nav:/switch a "+ref), back).Build()
	}

	errCard := func(message string) *Card {
		return card.Markdown(message).Buttons(DefaultBtn(e.i18n.T(MsgCardBack), previewAction+ref)).Build()
	}
	if action == "c" || action == "m" {
		cwd, err := filepath.Abs(agent.(privateSessionReuseAgent).GetWorkDir())
		if err != nil || entry.WorkDir != cwd {
			return errCard(e.i18n.T(MsgSessionOwnershipUnknown))
		}
	}
	if localID, local := strings.CutPrefix(entry.ID, localSessionPrefix); local {
		if action != "s" {
			return errCard(e.i18n.T(MsgSwitchNoMatch))
		}
		if _, err := sessions.SwitchSession(key, localID); err != nil {
			return errCard(e.i18n.Tf(MsgError, err))
		}
		e.cleanupInteractiveStateAfterSwitch(e.interactiveKeyForSessionKey(key))
	} else if entry.ID != sessions.GetOrCreateActive(key).GetAgentSessionID() || !e.activeSessionAccessible(agent, sessions, key, true) {
		controller, canStop := agent.(privateSessionWriterControl)
		if action == "c" {
			if !canStop || ticket == "" {
				return errCard(e.i18n.T(MsgSharedSessionBusy))
			}
			if err := controller.StopPrivateSessionWriter(e.ctx, entry.ID, ticket); err != nil {
				slog.Warn("stop private session writer", "error", err)
				return errCard(e.i18n.T(MsgPrivateSessionStopChanged))
			}
		}
		if action == "m" && !e.stopManagedSessionWriter(sessions, entry.ID, e.interactiveKeyForSessionKey(key)) {
			return errCard(e.i18n.T(MsgSharedSessionBusy))
		}
		if e.privateSessionWriterBusy(agent, sessions, entry.ID) {
			if action == "s" {
				_, managed, _, _ := e.managedSessionWriter(sessions, entry.ID, "")
				if managed != nil {
					return card.Markdown(e.i18n.T(MsgSharedSessionBusy)).
						Buttons(DangerBtn(e.i18n.T(MsgPrivateSessionStop), "act:/switch m "+ref),
							DefaultBtn(e.i18n.T(MsgCardBack), previewAction+ref)).Build()
				}
				if canStop {
					ticket, count, err := controller.PrivateSessionWriterImpact(entry.ID)
					if err != nil {
						slog.Warn("inspect private session writer", "error", err)
					}
					if err == nil && ticket != "" {
						return card.Markdown(e.i18n.Tf(MsgPrivateSessionStopImpact, count)).
							Buttons(DangerBtn(e.i18n.T(MsgPrivateSessionStop), "act:/switch c "+ref+" "+ticket),
								DefaultBtn(e.i18n.T(MsgCardBack), previewAction+ref)).Build()
					}
				}
			}
			return errCard(e.i18n.T(MsgSharedSessionBusy))
		}
		if _, owned := sessions.OwnedAgentSessionIDs(key)[entry.ID]; owned {
			if sessions.SwitchToAgentSession(key, entry.ID, agent.Name(), entry.Summary) == nil {
				return errCard(e.switchFailureText(sessions, entry.ID, ref))
			}
			e.cleanupInteractiveStateAfterSwitch(e.interactiveKeyForSessionKey(key))
		} else if failure := e.switchToBorrowedSession(agent, sessions, key, entry); failure != "" {
			return errCard(failure)
		}
	}
	return e.privateSessionResultCard(card, agent, sessions, key, entry)
}

func (e *Engine) privateSessionResultCard(card *CardBuilder, agent Agent, sessions *SessionManager, key string, entry AgentSessionInfo) *Card {
	ref := sessionPickerQuery(sessions, entry.ID)
	return card.Note(e.i18n.T(MsgPrivateSessionSelected)).
		PaginatedMarkdown(e.privateSessionText(agent, sessions, key, entry.ID, 5, 0, false)).
		Buttons(DefaultBtn(e.i18n.T(MsgPrivateSessionMore), "nav:/switch h "+ref),
			DefaultBtn(e.i18n.T(MsgPrivateSessionActivity), "nav:/switch a "+ref),
			DefaultBtn(e.i18n.T(MsgCardBack), "nav:/list")).Build()
}

func (e *Engine) replyPrivateSessionSwitch(p Platform, msg *Message, agent Agent, sessions *SessionManager, entry AgentSessionInfo, displayedID string) {
	key := e.messageLaneKey(msg)
	if supportsCards(p) {
		name := sessions.GetSessionName(entry.ID)
		if name == "" {
			name = entry.Summary
		}
		if name == "" {
			name = e.i18n.T(MsgListEmptySummary)
		}
		e.replyWithCard(p, msg.ReplyCtx, e.privateSessionResultCard(NewCard().Title(truncateHistoryEntry(name, 60), "turquoise"), agent, sessions, key, entry))
		return
	}
	e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgSwitchSuccess, entry.Summary, displayedID, entry.MessageCount)+"\n\n"+
		e.privateSessionText(agent, sessions, key, entry.ID, 5, 600, false))
}
