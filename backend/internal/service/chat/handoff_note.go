package chat

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/sessionartifacts"
)

// SessionTurns returns every turn Tallpine holds for a session, oldest first: the
// completed Chat exchanges merged by time with the stored Terminal UI turns.
// A turn is written to one of the two stores only, so merging never repeats it.
// A session that has never been in Chat simply has no conversation.
func (s *Service) SessionTurns(ctx context.Context, id domain.SessionID) ([]domain.HandoffTurn, error) {
	var turns []domain.HandoffTurn
	conversation, err := s.store.ConversationForSession(ctx, id)
	switch {
	case errors.Is(err, domain.ErrNoConversation):
	case err != nil:
		return nil, err
	case s.reader != nil:
		rows, readErr := s.reader.LoadConversationSnapshot(ctx, conversation.ID)
		if readErr != nil {
			return nil, fmt.Errorf("load conversation %s turns: %w", conversation.ID, readErr)
		}
		turns = chatHandoffTurns(rows.Turns, rows.Messages, rows.Activities)
	}
	stored, err := s.store.ListTerminalTurns(ctx, id)
	if err != nil {
		return nil, err
	}
	turns = append(turns, stored...)
	sort.SliceStable(turns, func(i, j int) bool { return turns[i].At.Before(turns[j].At) })
	return turns, nil
}

// chatHandoffTurns reduces a conversation to one request and one response per
// turn, with the turn's tool calls. A request is what a person typed or what was
// sent to the session through Tallpine; the daemon's own messages are not
// requests.
//
// A turn that did not complete is listed with its state: an interrupted or
// failed turn can hold hours of work, and its last assistant message is the
// partial output it left. Left out are turns a rollback took back, queued
// messages the user withdrew, and queued messages delivered inside another
// turn, which that turn answers.
//
// Each turn is credited to the provider that answered it: the one the newest
// switch marker before it brought in. Turns before the first marker were the
// first source's. Sequences are the conversation's, so an edit's new branch,
// whose turns come after the marker of the agent it runs on, is credited too.
func chatHandoffTurns(turns []domain.ConversationTurn, messages []domain.ConversationMessage, activities []domain.ConversationActivity) []domain.HandoffTurn {
	type marker struct {
		sequence int64
		target   domain.AgentHarness
	}
	var markers []marker
	var firstSource domain.AgentHarness
	for _, activity := range activities {
		var detail providerSwitchActivityDetail
		if activity.Kind != domain.ActivityKindSystem || json.Unmarshal(activity.Detail, &detail) != nil || detail.Event != "provider_switch" {
			continue
		}
		if len(markers) == 0 {
			firstSource = detail.SourceHarness
		}
		markers = append(markers, marker{sequence: activity.Sequence, target: detail.TargetHarness})
	}
	sort.Slice(markers, func(i, j int) bool { return markers[i].sequence < markers[j].sequence })
	answeredBy := func(sequence int64) domain.AgentHarness {
		harness := firstSource
		for _, m := range markers {
			if m.sequence < sequence {
				harness = m.target
			}
		}
		return harness
	}
	type exchange struct {
		turn            *domain.ConversationTurn
		user, assistant *domain.ConversationMessage
		tools           []domain.HandoffToolCall
	}
	exchanges := make(map[string]*exchange, len(turns))
	for index := range turns {
		turn := &turns[index]
		if turn.RolledBackAt == nil && turn.State != domain.TurnStateCancelled && turn.DeliveredInTurnID == "" {
			exchanges[turn.ID] = &exchange{turn: turn}
		}
	}
	for index := range messages {
		message := &messages[index]
		pair := exchanges[message.TurnID]
		// A finished turn's messages are settled with it, so a streaming one
		// there is superseded. An unfinished turn keeps whatever it streamed:
		// the orphan settlement marks the turn failed without settling its
		// messages, and that text is the only output the turn left.
		if pair == nil || (message.Streaming && pair.turn.State.Answered()) {
			continue
		}
		switch message.Role {
		case domain.MessageRoleUser:
			asked := message.Origin == domain.MessageOriginHuman || message.Origin == domain.MessageOriginAutomation
			if asked && (pair.user == nil || message.Sequence < pair.user.Sequence) {
				pair.user = message
			}
		case domain.MessageRoleAssistant:
			if pair.assistant == nil || message.Sequence > pair.assistant.Sequence {
				pair.assistant = message
			}
		}
	}
	sortedActivities := slices.Clone(activities)
	sort.SliceStable(sortedActivities, func(i, j int) bool { return sortedActivities[i].Sequence < sortedActivities[j].Sequence })
	for _, activity := range sortedActivities {
		if pair := exchanges[activity.TurnID]; pair != nil {
			if call, ok := domain.HandoffToolCallFromActivity(activity); ok {
				pair.tools = append(pair.tools, call)
			}
		}
	}
	listed := make([]*exchange, 0, len(exchanges))
	for _, answer := range unpromptedAnswers(messages) {
		request := &domain.ConversationMessage{Sequence: answer.Sequence, Text: domain.UnpromptedTurnRequest, CreatedAt: answer.CreatedAt}
		listed = append(listed, &exchange{user: request, assistant: answer})
	}
	for _, pair := range exchanges {
		if pair.user == nil || strings.TrimSpace(pair.user.Text) == "" {
			continue
		}
		// A completed turn that said nothing and ran nothing has nothing to show.
		if pair.turn.State.Answered() && pair.assistant == nil && len(pair.tools) == 0 {
			continue
		}
		listed = append(listed, pair)
	}
	sort.Slice(listed, func(i, j int) bool { return listed[i].user.Sequence < listed[j].user.Sequence })
	out := make([]domain.HandoffTurn, 0, len(listed))
	for _, pair := range listed {
		turn := domain.HandoffTurn{UserRequest: pair.user.Text, At: pair.user.CreatedAt, Harness: answeredBy(pair.user.Sequence)}
		if pair.assistant != nil {
			turn.AgentResponse = pair.assistant.Text
		}
		if pair.turn != nil {
			turn.State, turn.Error = pair.turn.State, pair.turn.ErrorMessage
		}
		turn.ToolCallsOmitted = max(0, len(pair.tools)-domain.HandoffToolCallLimit)
		turn.ToolCalls = pair.tools[turn.ToolCallsOmitted:]
		out = append(out, turn)
	}
	return out
}

// unpromptedAnswers finds the assistant output no turn owns. After a turn
// completes a provider can keep working (a monitor wakeup, a background task
// finishing) and its messages carry no turn, so no completed turn lists them.
// Each run of such output between two turns becomes one turn of its own: a
// placeholder request and the run's last assistant message as the answer, which
// this returns.
func unpromptedAnswers(messages []domain.ConversationMessage) []*domain.ConversationMessage {
	runs := map[int64]*domain.ConversationMessage{}
	var order []int64
	var owned []int64
	for index := range messages {
		if m := &messages[index]; m.TurnID != "" {
			owned = append(owned, m.Sequence)
		}
	}
	for index := range messages {
		m := &messages[index]
		if m.TurnID != "" || m.Role != domain.MessageRoleAssistant || strings.TrimSpace(m.Text) == "" {
			continue
		}
		var run int64
		for _, sequence := range owned {
			if sequence < m.Sequence {
				run = max(run, sequence)
			}
		}
		if last := runs[run]; last == nil {
			order = append(order, run)
			runs[run] = m
		} else if m.Sequence > last.Sequence {
			runs[run] = m
		}
	}
	out := make([]*domain.ConversationMessage, 0, len(order))
	for _, run := range order {
		out = append(out, runs[run])
	}
	return out
}

// HandoffNote builds the note a provider receives when it takes over record's
// session. It reads Tallpine's own stores and the workspace only: no provider is
// asked to summarise, and nothing is written.
func (s *Service) HandoffNote(ctx context.Context, record domain.SessionRecord, target domain.AgentHarness, switchID string) (string, error) {
	input, err := s.handoffNoteInput(ctx, record, target, switchID)
	if err != nil {
		return "", err
	}
	input.ChangedFiles = handoffChangedFiles(ctx, record.Metadata.WorkspacePath, record.Metadata.DiffBaseSHA)
	return domain.BuildHandoffNote(input), nil
}

// ClearedContextNote builds the note for an agent whose context was cleared
// where Tallpine could not run the clear itself, such as a /clear typed in a
// Terminal UI. It is the note a Chat /clear hands over with: the task, the
// workspace state, the artifacts and a record of the conversation. The agent
// keeps running, so it waits for the user instead of reporting back.
func (s *Service) ClearedContextNote(ctx context.Context, id domain.SessionID) (string, error) {
	record, found, err := s.sessions.GetSession(ctx, id)
	if err != nil {
		return "", fmt.Errorf("read session %s: %w", id, err)
	}
	if !found {
		return "", ports.ErrSessionNotFound
	}
	input, err := s.handoffNoteInput(ctx, record, record.Harness, "")
	if err != nil {
		return "", err
	}
	input.ContextCleared, input.Terminal = true, false
	input.ChangedFiles = handoffChangedFiles(ctx, record.Metadata.WorkspacePath, record.Metadata.DiffBaseSHA)
	return domain.BuildHandoffNote(input), nil
}

// handoffNoteInput is the note's input without the changed files, which need
// git and can run while the outgoing provider stops.
func (s *Service) handoffNoteInput(ctx context.Context, record domain.SessionRecord, target domain.AgentHarness, switchID string) (domain.HandoffNoteInput, error) {
	turns, err := s.SessionTurns(ctx, record.ID)
	if err != nil {
		return domain.HandoffNoteInput{}, err
	}
	artifactDir, artifacts := s.handoffArtifacts(ctx, record)
	return domain.HandoffNoteInput{
		SwitchID:      switchID,
		SourceHarness: record.Harness,
		TargetHarness: target,
		SessionTitle:  record.DisplayName,
		Project:       string(record.ProjectID),
		WorkspacePath: record.Metadata.WorkspacePath,
		Branch:        record.Metadata.Branch,
		At:            s.now(),
		OriginalTask:  record.Metadata.Prompt,
		ArtifactDir:   artifactDir,
		Artifacts:     artifacts,
		Turns:         turns,
		Terminal:      domain.NormalizeSessionMode(record.Mode) == domain.SessionModeTUI,
	}, nil
}

// handoffArtifacts returns the session's artifact directory and its files,
// most recently updated first. A directory that cannot be read lists none.
func (s *Service) handoffArtifacts(ctx context.Context, record domain.SessionRecord) (string, []domain.SessionArtifactFile) {
	dir := sessionartifacts.Resolve(s.dataDir, record.ID, record.Metadata.ArtifactDir)
	files, err := sessionartifacts.List(ctx, dir)
	if err != nil {
		s.log.Debug("list artifacts for handoff note", "session", record.ID, "error", err)
		return filepath.ToSlash(dir), nil
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].UpdatedAt.After(files[j].UpdatedAt) })
	return filepath.ToSlash(dir), files
}

// SessionHistory returns one page of a session's turns, newest first, with the
// total number Tallpine holds. It backs `tallpine session history`, which lets the agent
// that took over read what the handoff note left out.
func (s *Service) SessionHistory(ctx context.Context, id domain.SessionID, offset, limit int) ([]domain.HandoffTurn, int, error) {
	if _, found, err := s.sessions.GetSession(ctx, id); err != nil {
		return nil, 0, err
	} else if !found {
		return nil, 0, ports.ErrSessionNotFound
	}
	turns, err := s.SessionTurns(ctx, id)
	if err != nil {
		return nil, 0, err
	}
	total := len(turns)
	page := make([]domain.HandoffTurn, 0, limit)
	for index := total - 1 - offset; index >= 0 && len(page) < limit; index-- {
		page = append(page, turns[index])
	}
	return page, total, nil
}

// handoffChangedFiles lists what the session changed in its workspace: tracked
// files that differ from the diff base, then untracked ones. It is the note's
// view of what is on disk, since tool calls are not carried. A workspace git
// cannot read yields no list; that must never block a switch.
func handoffChangedFiles(ctx context.Context, workspace, base string) []string {
	if strings.TrimSpace(workspace) == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	seen := make(map[string]bool)
	var files []string
	for _, args := range [][]string{
		{"diff", "--name-only", "-z", cmp.Or(strings.TrimSpace(base), "HEAD")},
		{"ls-files", "-z", "-o", "--exclude-standard"},
	} {
		cmd := ports.DefaultGit().Command(ctx, workspace, args...)
		// A child git leaves holding the pipe open must not stretch the timeout.
		cmd.WaitDelay = time.Second
		out, err := cmd.Output()
		if err != nil {
			continue
		}
		for _, name := range bytes.Split(out, []byte{0}) {
			if file := string(name); file != "" && !seen[file] {
				seen[file] = true
				files = append(files, file)
			}
		}
	}
	return files
}
