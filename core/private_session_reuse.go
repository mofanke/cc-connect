package core

import (
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
)

var ErrAgentSessionBusy = errors.New("agent session already has an active writer")

type directSessionPlatform interface {
	IsDirectSession(sessionKey string) bool
}

type privateSessionReuseAgent interface {
	SupportsPrivateSessionReuse() bool
	GetWorkDir() string
}

func (e *Engine) mayReusePrivateSession(p Platform, agent Agent, key, actor string) bool {
	direct, ok := p.(directSessionPlatform)
	if !ok || actor == "" || !e.isAdmin(actor) {
		return false
	}
	key = BaseKeyForLaneKey(key)
	reusable, ok := agent.(privateSessionReuseAgent)
	return ok && reusable.SupportsPrivateSessionReuse() && direct.IsDirectSession(key) && sessionActorAllowed(p, key, actor)
}

func (s *Session) borrowedWorkDir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.BorrowedAgentWorkDir
}

// sharedAgentSession identifies the original transcript for a private
// administrator binding, without giving that binding ownership over it.
func (sm *SessionManager) sharedAgentSession(id string) bool {
	if id == "" {
		return false
	}
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	for _, session := range sm.sessions {
		session.mu.Lock()
		shared := session.BorrowedAgentWorkDir != "" && session.AgentSessionID == id
		session.mu.Unlock()
		if shared {
			return true
		}
	}
	return false
}

func (sm *SessionManager) agentSessionBusy(id string, except *Session) bool {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	for _, session := range sm.sessions {
		if session == except {
			continue
		}
		session.mu.Lock()
		busy := session.AgentSessionID == id && session.busy
		session.mu.Unlock()
		if busy {
			return true
		}
	}
	return false
}

// switchToBorrowedSession affects only the private conversation's selection.
func (e *Engine) switchToBorrowedSession(agent Agent, sessions *SessionManager, key string, matched AgentSessionInfo) string {
	if e.privateSessionWriterBusy(agent, sessions, matched.ID) {
		return e.i18n.T(MsgSharedSessionBusy)
	}
	cwd, err := filepath.Abs(agent.(privateSessionReuseAgent).GetWorkDir())
	if err != nil || cwd != matched.WorkDir {
		return e.i18n.T(MsgSessionOwnershipUnknown)
	}
	if sessions.switchToAgentSession(key, matched.ID, agent.Name(), matched.Summary, cwd) == nil {
		return e.switchFailureText(sessions, matched.ID, matched.ID)
	}
	e.cleanupInteractiveStateAfterSwitch(e.interactiveKeyForSessionKey(key))
	return ""
}

func (e *Engine) privateSessionWriterBusy(agent Agent, sessions *SessionManager, id string) bool {
	if sessions.agentSessionBusy(id, nil) {
		return true
	}
	_, managed, _, inUse := e.managedSessionWriter(sessions, id, "")
	if managed != nil {
		return inUse
	}
	if checker, ok := agent.(interface{ PrivateSessionWriterBusy(string) (bool, error) }); ok {
		busy, err := checker.PrivateSessionWriterBusy(id)
		if err != nil {
			slog.Warn("check private session writer", "error", err)
		}
		return busy
	}
	return false
}

func (e *Engine) sessionHistory(agent Agent, sessions *SessionManager, session *Session, limit int) ([]HistoryEntry, error) {
	entries := session.GetHistory(limit)
	id := session.GetAgentSessionID()
	if id != "" && (len(entries) == 0 || sessions.sharedAgentSession(id)) {
		if hp, ok := agent.(HistoryProvider); ok {
			history, err := hp.GetSessionHistory(e.ctx, id, limit)
			if err != nil {
				return nil, fmt.Errorf("read agent session history: %w", err)
			}
			return history, nil
		}
	}
	return entries, nil
}

func (e *Engine) activeSessionAccessible(agent Agent, sessions *SessionManager, key string, privateReuse bool) bool {
	if e.activeSessionOwned(sessions, key) {
		return true
	}
	if !privateReuse {
		return false
	}
	session := sessions.GetOrCreateActive(key)
	cwd, err := filepath.Abs(agent.(privateSessionReuseAgent).GetWorkDir())
	return err == nil && session.borrowedWorkDir() == cwd
}

// prepareSharedSessionTurn releases a cached idle process from a different
// conversation before opening the same transcript with this turn's settings.
func (e *Engine) prepareSharedSessionTurn(sessions *SessionManager, session *Session, key string) bool {
	id := session.GetAgentSessionID()
	if sessions.agentSessionBusy(id, session) {
		return false
	}
	otherKey, other, owner, otherInUse := e.managedSessionWriter(sessions, id, key)
	if other == nil {
		return true
	}
	if otherInUse {
		return false
	}
	generation, locked := owner.TryLock()
	if !locked {
		return false
	}
	defer owner.UnlockWithoutUpdate(generation)
	e.cleanupInteractiveState(otherKey, other)
	return e.awaitSessionClose(otherKey) && !e.hasUnsafeResume(otherKey, id)
}

// managedSessionWriter matches the selected backend transcript and its store.
// A takeover must never stop a replacement from a different conversation.
func (e *Engine) managedSessionWriter(sessions *SessionManager, id, except string) (key string, writer *interactiveState, owner *Session, inUse bool) {
	e.interactiveMu.Lock()
	for stateKey, state := range e.interactiveStates {
		if except == stateKey || state == nil {
			continue
		}
		state.mu.Lock()
		if state.agentSession != nil && state.agentSession.CurrentSessionID() == id && state.busySession != nil && state.busySession.manager == sessions {
			writer, key, owner = state, stateKey, state.busySession
			inUse = state.pending != nil || state.pendingUserInput != nil ||
				state.unsolicitedTurnActive || activeSessionGoal(state.agentSession)
		}
		state.mu.Unlock()
		if writer != nil {
			break
		}
	}
	e.interactiveMu.Unlock()
	return key, writer, owner, inUse
}

func (e *Engine) stopManagedSessionWriter(sessions *SessionManager, id, except string) bool {
	key, state, owner, inUse := e.managedSessionWriter(sessions, id, except)
	if state == nil {
		return !sessions.agentSessionBusy(id, nil)
	}
	if (inUse || owner.Busy()) && !e.stopInteractiveSessionWithOptions(key, true, nil, state) {
		return false
	}
	generation, locked := owner.TryLock()
	if !locked {
		return false
	}
	defer owner.UnlockWithoutUpdate(generation)
	e.cleanupInteractiveState(key, state)
	return e.awaitSessionClose(key) && !e.hasUnsafeResume(key, id)
}
