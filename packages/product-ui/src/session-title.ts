/**
 * The one title a session shows on desktop and mobile.
 *
 * Candidates are filtered on trimmed content, not truthiness: a displayName of
 * " " is truthy, so a `??`/`||` chain stopped there and rendered a card with no
 * title, while the other app showed the id. Whitespace is not a name.
 *
 * `issueId` is where the daemon stores the task name (desktop's New task dialog
 * sends it as the Title). issueTitle/userPrompt/summary follow for clients that
 * carry them.
 */
export type SessionTitleFields = {
	id: string;
	displayName?: string | null;
	issueId?: string | null;
	issueTitle?: string | null;
	userPrompt?: string | null;
	summary?: string | null;
};

export function sessionTitle(session: SessionTitleFields): string {
	const candidates = [session.displayName, session.issueId, session.issueTitle, session.userPrompt, session.summary];
	for (const candidate of candidates) {
		const trimmed = candidate?.trim();
		if (trimmed) return trimmed;
	}
	// `id` is server-assigned and never blank; trimmed anyway so the result is
	// a non-empty string unconditionally.
	return session.id.trim() || session.id;
}
