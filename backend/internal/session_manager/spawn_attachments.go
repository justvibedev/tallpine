package sessionmanager

import (
	"context"
	"fmt"

	"tallpine.eu/tallpine/backend/internal/attachmentstore"
	"tallpine.eu/tallpine/backend/internal/domain"
	"tallpine.eu/tallpine/backend/internal/ports"
	"tallpine.eu/tallpine/backend/internal/session_manager/spawn"
)

// attachmentsDir is the worktree-relative directory where spawn file
// attachments are projected for agents.
const attachmentsDir = attachmentstore.WorkspaceDir

// writeSpawnAttachments writes canonical and worktree-projected copies named
// attachment-1<ext>, attachment-2<ext>, ... and returns the worktree-relative
// paths in order. The projections are excluded from git via info/exclude.
func (m *Manager) writeSpawnAttachments(ctx context.Context, id domain.SessionID, workspacePath string, attachments []ports.SpawnAttachment) ([]string, error) {
	refs := spawn.AttachmentRefs(attachments)
	for i, a := range attachments {
		if err := m.attachments.Put(ctx, id, workspacePath, spawn.AttachmentName(i, a), a.Data); err != nil {
			return nil, fmt.Errorf("write attachment %d: %w", i+1, err)
		}
	}
	return refs, nil
}

// putCanonicalSpawnAttachments stores the canonical copies only, under the
// same names writeSpawnAttachments uses, for an asynchronous spawn whose
// worktree does not exist yet.
func (m *Manager) putCanonicalSpawnAttachments(ctx context.Context, id domain.SessionID, attachments []ports.SpawnAttachment) error {
	for i, attachment := range attachments {
		if err := m.attachments.PutCanonical(ctx, id, spawn.AttachmentName(i, attachment), attachment.Data); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) importAttachments(ctx context.Context, rec domain.SessionRecord) error {
	if rec.Metadata.WorkspacePath == "" {
		return nil
	}
	return m.attachments.ImportWorkspace(ctx, rec.ID, rec.Metadata.WorkspacePath)
}

func (m *Manager) restoreAttachments(ctx context.Context, id domain.SessionID, workspace ports.WorkspaceInfo) error {
	_, err := m.attachments.MaterializeWorkspace(ctx, id, workspace.Path, func() error {
		if err := m.workspace.AddExclude(ctx, workspace, "/"+attachmentsDir+"/"); err != nil {
			return fmt.Errorf("exclude restored attachments: %w", err)
		}
		return nil
	})
	return err
}

func (m *Manager) cleanupAttachments(ctx context.Context, id domain.SessionID) {
	if err := m.attachments.RemoveSession(ctx, id); err != nil {
		m.logger.Warn("attachment cleanup failed", "sessionID", id, "error", err)
	}
}
