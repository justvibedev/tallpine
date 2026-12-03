package turnnotify

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"tallpine.eu/tallpine/backend/internal/brand"
	"tallpine.eu/tallpine/backend/internal/domain"
)

// maxReasonCharacters bounds an approval's stated reason and
// maxRequestIDCharacters its request id. With the command (500) and the short
// prefix they fit MaxReportTextCharacters whole.
const (
	maxToolNameCharacters  = 40
	maxReasonCharacters    = 150
	minReasonCharacters    = 10
	maxRequestIDCharacters = 128
	// prefixReserve is what the report's fixed text (label, session id, hint)
	// may use before the waiting text.
	prefixReserve = 280
)

// safeBranchName is the shape of a branch name rendered verbatim in an [auto] line.
var safeBranchName = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)

// Message renders the synthesized report text within the report size limit.
func Message(kind string, rec domain.SessionRecord, last string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[auto] %s: ", kind)
	switch kind {
	case KindExited:
		b.WriteString("the worker's agent session ended")
	case KindUsageLimited:
		// last carries "<reset>[|auto]" here; it is never quoted as a message.
		until, auto, _ := strings.Cut(last, "|")
		fmt.Fprintf(&b, "the worker's turn was stopped by the provider's usage limit; it is paused until %s", until)
		if auto != "" {
			b.WriteString(" and resumes automatically then, no action needed")
		} else {
			b.WriteString("; it will NOT resume by itself, so message it or resume it after then")
		}
		last = ""
	case KindAuthRequired:
		fmt.Fprintf(&b, "the worker's agent (%s) needs login: its authentication expired, so it is waiting and cannot continue; run the harness login, then resume it with `%s session resume-agent %s`", rec.Harness, brand.CLIName, rec.ID)
	case KindTerminalPrompt:
		fmt.Fprintf(&b, "the worker's agent is blocked on a permission prompt in its terminal; open session %s to answer it", rec.ID)
	case KindTerminalWait:
		fmt.Fprintf(&b, "the worker's agent is waiting for input in its terminal (a question, a login or a prompt); check session %s", rec.ID)
	case KindInputRequired:
		fmt.Fprintf(&b, "the worker's agent is blocked on a prompt; answer it in session %s (or `%s session approve|deny <session> <requestId>` where the project allows it)", rec.ID, brand.CLIName)
	case KindContextThrash:
		b.WriteString(contextThrashNotice)
	case KindStartFailed:
		fmt.Fprintf(&b, "the worker's agent failed to start and is not running; retry it with `%s session resume-agent %s` or kill it", brand.CLIName, rec.ID)
	default:
		b.WriteString("the worker's turn ended and it went idle; this is a turn result, not a claim that the task is complete")
	}
	// A prompt is decided from its command, not its branch; the branch would only
	// eat the budget the command needs.
	if rec.Metadata.Branch != "" && kind != KindInputRequired && !terminalKind(kind) {
		if safeBranchName.MatchString(rec.Metadata.Branch) {
			fmt.Fprintf(&b, " (branch `%s`)", rec.Metadata.Branch)
		} else {
			// The worker controls its branch name; an odd one is data, not part
			// of Tallpine's own sentence.
			fmt.Fprintf(&b, " (branch %s)", domain.FrameUntrusted(string(rec.ID), truncate(rec.Metadata.Branch, 200)))
		}
	}
	b.WriteString(".")
	if last = strings.TrimSpace(last); last != "" {
		switch kind {
		case KindStartFailed, KindContextThrash:
			b.WriteString("\nError: ")
		case KindInputRequired, KindTerminalPrompt, KindTerminalWait:
			b.WriteString("\n")
			// Whatever the prefix leaves of the report limit: the command must
			// not be cut by a smaller excerpt cap.
			b.WriteString(framedWithin(rec, last, domain.MaxReportTextCharacters-utf8.RuneCountInString(b.String())))
			return truncate(b.String(), domain.MaxReportTextCharacters)
		default:
			b.WriteString(lastMessageLabel)
		}
		room := domain.MaxReportTextCharacters - utf8.RuneCountInString(b.String())
		if kind == KindStartFailed || kind == KindContextThrash {
			b.WriteString(framedWithin(rec, truncate(last, MaxExcerptCharacters), room))
		} else {
			b.WriteString(framedExcerpt(rec, last, room))
		}
		// A label with nothing after it (no room for the frame) is noise.
		if out := b.String(); strings.HasSuffix(out, lastMessageLabel) || strings.HasSuffix(out, "\nError: ") {
			return truncate(strings.TrimRight(out, " "), domain.MaxReportTextCharacters)
		}
	}
	return truncate(b.String(), domain.MaxReportTextCharacters)
}
