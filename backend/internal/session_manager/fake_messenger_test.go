package sessionmanager

import (
	"context"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
)

type fakeMessenger struct {
	msgs   []string
	err    error
	errFor func(domain.SessionID, string) error
	onSend func(domain.SessionID, string)
}

func (m *fakeMessenger) Send(_ context.Context, id domain.SessionID, msg string) error {
	m.msgs = append(m.msgs, msg)
	if m.onSend != nil {
		m.onSend(id, msg)
	}
	if m.errFor != nil {
		return m.errFor(id, msg)
	}
	return m.err
}

type cancelOnDeliverMessenger struct {
	cancel context.CancelFunc
}

func (m *cancelOnDeliverMessenger) Send(context.Context, domain.SessionID, string) error {
	m.cancel()
	return context.DeadlineExceeded
}

// blockOnSendMessenger records sends and flips the session to ActivityBlocked
// right after the initial message is delivered, simulating a prompt that
// immediately triggers a tool-permission dialog.
type blockOnSendMessenger struct {
	msgs      []string
	sessionID domain.SessionID
	store     *fakeStore
}

func (m *blockOnSendMessenger) Send(_ context.Context, _ domain.SessionID, msg string) error {
	m.msgs = append(m.msgs, msg)
	if rec, ok := m.store.sessions[m.sessionID]; ok {
		rec.Activity.State = domain.ActivityBlocked
		m.store.sessions[m.sessionID] = rec
	}
	return nil
}

// flipOnNudgeMessenger records sends like fakeMessenger and additionally flips a
// session to ActivityActive the first time it receives an Enter-only nudge (an
// empty message), simulating the agent accepting the prompt after the retry.
type flipOnNudgeMessenger struct {
	msgs      []string
	sessionID domain.SessionID
	store     *fakeStore
	flipped   bool
}

func (m *flipOnNudgeMessenger) Send(_ context.Context, _ domain.SessionID, msg string) error {
	m.msgs = append(m.msgs, msg)
	if msg == "" && !m.flipped {
		rec, ok := m.store.sessions[m.sessionID]
		if ok {
			rec.Activity.State = domain.ActivityActive
			m.store.sessions[m.sessionID] = rec
		}
		m.flipped = true
	}
	return nil
}

// advancePromptOnNudgeMessenger models an Enter-only nudge whose prompt is
// accepted (UserPromptSubmit advances LatestUserPromptAt) while the turn
// completes within the poll gap, so Activity never settles on Active.
type advancePromptOnNudgeMessenger struct {
	msgs      []string
	sessionID domain.SessionID
	store     *fakeStore
	at        time.Time
	advanced  bool
}

func (m *advancePromptOnNudgeMessenger) Send(_ context.Context, _ domain.SessionID, msg string) error {
	m.msgs = append(m.msgs, msg)
	if msg == "" && !m.advanced {
		if rec, ok := m.store.sessions[m.sessionID]; ok {
			rec.Metadata.LatestUserPromptAt = m.at
			m.store.sessions[m.sessionID] = rec
		}
		m.advanced = true
	}
	return nil
}
