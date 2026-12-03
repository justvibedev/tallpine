import type { ReactNode } from "react";

export type ProjectSetupAlert = {
	icon?: ReactNode;
	message: string;
	title: string;
	tone: "warning" | "error";
};

/** The warning or error box under the project setup form's agent rows. */
export function ProjectSetupAlertView({ alert }: { alert: ProjectSetupAlert }) {
	return (
		<div
			role="alert"
			className={
				alert.tone === "warning"
					? "flex gap-2 rounded-lg border border-warning/30 bg-warning/10 px-3 py-2.5 text-xs leading-body-md"
					: "flex gap-2 rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2.5 text-xs leading-body-md"
			}
		>
			{alert.icon}
			<div className="min-w-0 space-y-0.5">
				<p
					className={
						alert.tone === "warning"
							? "font-medium text-[var(--color-text-agents-sheet-title)]"
							: "font-medium text-destructive"
					}
				>
					{alert.title}
				</p>
				<p className="text-[var(--color-text-agents-sheet-description)]">{alert.message}</p>
			</div>
		</div>
	);
}
