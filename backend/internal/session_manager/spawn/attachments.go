// Package spawn holds the parts of starting a session that need no Manager
// state: attachment naming, the diff base and the workspace prompt text. The
// spawn sequence itself stays on sessionmanager.Manager.
package spawn

import (
	"fmt"
	"strings"

	"tallpine.eu/tallpine/backend/internal/attachmentstore"
	"tallpine.eu/tallpine/backend/internal/ports"
)

// AttachmentName names the index-th attachment attachment-<n><ext>.
func AttachmentName(index int, attachment ports.SpawnAttachment) string {
	ext := attachment.Ext
	if ext == "" {
		ext = ".bin"
	}
	return fmt.Sprintf("attachment-%d%s", index+1, ext)
}

// AttachmentRefs names the attachments as the prompt will reference them.
// The reference is worktree-relative and derived only from the attachment's
// position and type, so an asynchronous spawn can put the opening prompt on
// screen before the worktree those files land in exists.
func AttachmentRefs(attachments []ports.SpawnAttachment) []string {
	refs := make([]string, 0, len(attachments))
	for i, a := range attachments {
		refs = append(refs, attachmentstore.WorkspaceDir+"/"+AttachmentName(i, a))
	}
	return refs
}

// AppendAttachmentReferences appends a block listing the attached file paths so
// the agent knows to read them. Placed after the human's brief.
func AppendAttachmentReferences(prompt string, refs []string) string {
	if len(refs) == 0 {
		return prompt
	}
	var b strings.Builder
	b.WriteString(prompt)
	if strings.TrimSpace(prompt) != "" {
		b.WriteString("\n\n")
	}
	b.WriteString("Attached files (read these files in the workspace for context):")
	for _, ref := range refs {
		b.WriteString("\n- ")
		b.WriteString(ref)
	}
	return b.String()
}
