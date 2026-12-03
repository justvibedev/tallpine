import { annotationCancelListeners, annotationSubmitListeners } from "./BrowserPanelAnnotations.test.setup";
import {
	render,
	postMock,
	hookState,
	session,
	renderPanel,
	annotationPayload,
	PersistentBrowserPanelView,
} from "./BrowserPanel.test.setup";
import { act, fireEvent, renderHook, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { BrowserPanel, useBrowserAnnotationQueue } from "./BrowserPanel";
import { tallpineBridge } from "../lib/bridge";
import { TooltipProvider } from "./ui/tooltip";

describe("BrowserPanel", () => {
	it("enables annotation mode from the toolbar when a page is loaded", async () => {
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		renderPanel();

		await userEvent.click(screen.getByRole("button", { name: /annotate/i }));

		expect(hookState.setAnnotationMode).toHaveBeenCalledWith(true);
	});

	it("disables annotation mode when no page is loaded", () => {
		renderPanel();

		expect(screen.getByRole("button", { name: /annotate/i })).toBeDisabled();
	});

	it("disables annotation mode on an agent tab, whose page is its viewer's picture", async () => {
		hookState.navState = { ...hookState.navState, url: "https://en.wikipedia.org/wiki/Starfish" };
		const agentTab = { id: "a1", url: "https://en.wikipedia.org/wiki/Starfish", title: "Starfish", active: true, remote: { tabId: "R1" } };
		hookState.tabs = [agentTab];
		renderPanel();

		const button = screen.getByRole("button", { name: /annotate/i });
		expect(button).toBeDisabled();
		// The tooltip says why.
		fireEvent.pointerMove(button.closest('[data-slot="tooltip-trigger"]')!, { pointerType: "mouse" });
		await waitFor(() =>
			expect(document.querySelector('[data-slot="tooltip-content"]')).toHaveTextContent(
				"Annotate works in your tabs, not the agent's",
			),
		);
	});

	it("adds an annotation control row below the toolbar", async () => {
		hookState.navState = { ...hookState.navState, url: "https://example.test/docs" };
		hookState.annotationMode = true;
		hookState.annotationState = { count: 2, screenshotCount: 1, hasDraft: false };

		renderPanel();

		expect(screen.getByTestId("browser-toolbar")).toBeInTheDocument();
		const annotationToolbar = screen.getByTestId("browser-annotation-toolbar");
		expect(annotationToolbar.querySelector(".browser-panel__toolbar--annotation")).not.toBeNull();
		expect(screen.queryByRole("button", { name: "Exit annotation mode" })).not.toBeInTheDocument();
		expect(screen.getByText("2 annotations")).toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Send annotations" })).toHaveTextContent("2");
		expect(screen.getByRole("button", { name: "Send annotations" })).toHaveClass(
			"browser-panel__annotation-send",
			"bg-primary",
			"text-primary-foreground",
		);

		await userEvent.click(screen.getByRole("button", { name: "Take a screenshot" }));
		expect(hookState.annotationAction).toHaveBeenCalledWith("capture");

		await userEvent.click(screen.getByRole("button", { name: "Discard all comments" }));
		expect(hookState.annotationAction).toHaveBeenCalledWith("discard-all");
	});

	it("previews the original page while Enter or Space is held on the eye button", async () => {
		hookState.navState = { ...hookState.navState, url: "https://example.test/docs" };
		hookState.annotationMode = true;
		hookState.annotationState = { count: 2, screenshotCount: 0, hasDraft: false };
		renderPanel();
		const eye = screen.getAllByRole("button").find((b) => /original/i.test(b.getAttribute("aria-label") ?? ""))!;
		eye.focus();
		hookState.annotationAction.mockClear();

		fireEvent.keyDown(eye, { key: "Enter" });
		fireEvent.keyDown(eye, { key: "Enter", repeat: true });
		expect(hookState.annotationAction.mock.calls).toEqual([["preview-original"]]);
		fireEvent.keyUp(eye, { key: "Enter" });
		expect(hookState.annotationAction).toHaveBeenLastCalledWith("restore-preview");
	});

	it("sends submitted annotation instructions to the session agent", async () => {
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		render(
			<BrowserPanel
				active
				onTogglePopOut={() => undefined}
				poppedOut={false}
				session={{ ...session, status: "idle" }}
			/>,
		);

		act(() => {
			annotationSubmitListeners.forEach((listener) =>
				listener(annotationPayload("Make this button blue.", { selector: "button#save", width: 140, height: 36 })),
			);
		});

		expect(await screen.findByText("Sent")).toBeInTheDocument();
		expect(postMock).toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/send", {
			params: { path: { sessionId: "sess-1" } },
			body: {
				message: expect.stringContaining("Make this button blue."),
				userAuthored: true,
			},
		});
		const body = postMock.mock.calls[0][1].body as { message: string };
		expect(body.message).toContain("button#save");
		expect(body.message.length).toBeLessThanOrEqual(4096);
	});

	it("stages the captured snapshot and references it in the annotation message", async () => {
		postMock
			.mockResolvedValueOnce({ data: { paths: [".tallpine/attachments/browser-annotation.png"] } })
			.mockResolvedValueOnce({ data: {} });
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		render(
			<BrowserPanel active onTogglePopOut={() => undefined} poppedOut={false} session={{ ...session, status: "idle" }} />,
		);

		act(() => {
			annotationSubmitListeners.forEach((listener) =>
				listener({
					...annotationPayload("Make this button blue."),
					snapshot: { mimeType: "image/png", data: "cG5nLWJ5dGVz" },
				}),
			);
		});

		expect(await screen.findByText("Sent")).toBeInTheDocument();
		expect(postMock).toHaveBeenNthCalledWith(1, "/api/v1/sessions/{sessionId}/attachments", {
			params: { path: { sessionId: "sess-1" } },
			body: { attachments: [{ mimeType: "image/png", data: "cG5nLWJ5dGVz" }] },
		});
		const sendBody = postMock.mock.calls[1][1].body as { message: string; attachment?: unknown };
		expect(sendBody.attachment).toBeUndefined();
		expect(sendBody.message).toContain(".tallpine/attachments/browser-annotation.png");
	});

	it("omits the attachment field when the payload has no snapshot", async () => {
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		render(
			<BrowserPanel active onTogglePopOut={() => undefined} poppedOut={false} session={{ ...session, status: "idle" }} />,
		);

		act(() => {
			annotationSubmitListeners.forEach((listener) => listener(annotationPayload("Make this button blue.")));
		});

		expect(await screen.findByText("Sent")).toBeInTheDocument();
		const body = postMock.mock.calls[0][1].body as { attachment?: unknown };
		expect(body.attachment).toBeUndefined();
	});

	it("sends a follow-up annotation without waiting for an activity-state cycle", async () => {
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		renderPanel();

		act(() => {
			annotationSubmitListeners.forEach((listener) => listener(annotationPayload("Make this button blue.")));
		});
		expect(await screen.findByText("Sent")).toBeInTheDocument();
		expect(postMock).toHaveBeenCalledTimes(1);

		act(() => {
			annotationSubmitListeners.forEach((listener) => listener(annotationPayload("Make this button green.")));
		});

		expect(await screen.findByText("Sent")).toBeInTheDocument();
		expect(postMock).toHaveBeenCalledTimes(2);
		expect((postMock.mock.calls[1][1].body as { message: string }).message).toContain("Make this button green.");
	});

	it("serializes annotations in order exactly once while status remains working", async () => {
		let resolveFirstPost: (value: unknown) => void = () => undefined;
		let resolveSecondPost: (value: unknown) => void = () => undefined;
		postMock
			.mockReturnValueOnce(
				new Promise((resolve) => {
					resolveFirstPost = resolve;
				}),
			)
			.mockReturnValueOnce(
				new Promise((resolve) => {
					resolveSecondPost = resolve;
				}),
			)
			.mockResolvedValueOnce({ data: {} });
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		render(
			<BrowserPanel
				active
				onTogglePopOut={() => undefined}
				poppedOut={false}
				session={{ ...session, status: "working" }}
			/>,
		);
		const instructions = ["Make this button blue.", "Make this heading shorter.", "Reduce the card padding."];

		act(() => {
			annotationSubmitListeners.forEach((listener) => {
				instructions.forEach((instruction) => listener(annotationPayload(instruction)));
			});
		});

		expect(postMock).toHaveBeenCalledTimes(1);
		await act(async () => {
			resolveFirstPost({ data: {} });
		});
		await waitFor(() => expect(postMock).toHaveBeenCalledTimes(2));
		expect(postMock).toHaveBeenCalledTimes(2);
		await act(async () => {
			resolveSecondPost({ data: {} });
		});
		expect(await screen.findByText("Sent")).toBeInTheDocument();
		expect(postMock).toHaveBeenCalledTimes(3);
		expect(
			postMock.mock.calls.map(
				(call) => (call[1].body as { message: string }).message.match(/Comment: (.+)/)?.[1],
			),
		).toEqual(instructions);
	});

	it("preserves queued annotations while the BrowserPanelView is unmounted", async () => {
		let resolvePost: (value: unknown) => void = () => undefined;
		postMock
			.mockReturnValueOnce(
				new Promise((resolve) => {
					resolvePost = resolve;
				}),
			)
			.mockResolvedValueOnce({ data: {} });
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		const { rerender } = render(<PersistentBrowserPanelView currentSession={session} visible />);

		act(() => {
			annotationSubmitListeners.forEach((listener) => {
				listener(annotationPayload("Make this button blue."));
				listener(annotationPayload("Make this heading shorter."));
			});
		});
		expect(postMock).toHaveBeenCalledTimes(1);

		rerender(<TooltipProvider><PersistentBrowserPanelView currentSession={session} visible={false} /></TooltipProvider>);
		expect(postMock).toHaveBeenCalledTimes(1);

		await act(async () => {
			resolvePost({ data: {} });
		});
		await waitFor(() => expect(postMock).toHaveBeenCalledTimes(2));
		expect(postMock).toHaveBeenCalledTimes(2);
		expect((postMock.mock.calls[0][1].body as { message: string }).message).toContain("Make this button blue.");
		expect((postMock.mock.calls[1][1].body as { message: string }).message).toContain("Make this heading shorter.");

		rerender(<TooltipProvider><PersistentBrowserPanelView currentSession={session} visible /></TooltipProvider>);
		expect(await screen.findByText("Sent")).toBeInTheDocument();
		expect((postMock.mock.calls[1][1].body as { message: string }).message).toContain("Make this heading shorter.");
	});

	it("continues queued delivery across activity status changes", async () => {
		let resolvePost: (value: unknown) => void = () => undefined;
		postMock
			.mockReturnValueOnce(
				new Promise((resolve) => {
					resolvePost = resolve;
				}),
			)
			.mockResolvedValueOnce({ data: {} });
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		const { rerender } = renderPanel();
		const payload = annotationPayload("Make this button yellow.");

		act(() => {
			annotationSubmitListeners.forEach((listener) => {
				listener(payload);
				listener(annotationPayload("Make this button blue."));
			});
		});
		rerender(
			<TooltipProvider>
				<BrowserPanel
					active
					onTogglePopOut={() => undefined}
					poppedOut={false}
					session={{ ...session, status: "working" }}
				/>
			</TooltipProvider>,
		);
		await act(async () => {
			resolvePost({ data: {} });
		});
		rerender(
			<TooltipProvider>
				<BrowserPanel
					active
					onTogglePopOut={() => undefined}
					poppedOut={false}
					session={{ ...session, status: "idle" }}
				/>
			</TooltipProvider>,
		);
		expect(await screen.findByText("Sent")).toBeInTheDocument();
		expect(postMock).toHaveBeenCalledTimes(2);
	});

	it("sends submitted annotations while the session status is working", async () => {
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		render(
			<BrowserPanel
				active
				onTogglePopOut={() => undefined}
				poppedOut={false}
				session={{ ...session, status: "working" }}
			/>,
		);

		act(() => {
			annotationSubmitListeners.forEach((listener) =>
				listener(annotationPayload("Move this card higher.", { selector: "section", tag: "section", width: 320, height: 180 })),
			);
		});

		expect(await screen.findByText("Sent")).toBeInTheDocument();
		expect(postMock).toHaveBeenCalledTimes(1);
	});

	it.each([
		{ viewedHost: `ao-preview-${"a".repeat(32)}.localhost`, expectedUrl: "http://localhost:5173/design?x=1" },
		{ viewedHost: `ao-preview-${"b".repeat(32)}.localhost`, expectedUrl: "(unknown)" },
	])("maps only this session's preview URL in annotation chat ($viewedHost)", async ({ viewedHost, expectedUrl }) => {
		const ownPreview = `http://ao-preview-${"a".repeat(32)}.localhost:4321/`;
		const resolvePreviewUrl = vi.spyOn(tallpineBridge.remotes, "resolvePreviewUrl").mockResolvedValue(expectedUrl === "(unknown)" ? "" : expectedUrl);
		const previewUrl = vi.spyOn(tallpineBridge.remotes, "previewUrl");
		try {
			const { result } = renderHook(() => useBrowserAnnotationQueue({
				sessionId: "sess-1", hostId: "host-1", sourcePreviewUrl: "http://localhost:5173/", navUrl: ownPreview,
			}));
			const payload = annotationPayload("Fix this.");
			payload.session.page.url = `http://${viewedHost}:4321/design?x=1`;
			act(() => result.current.enqueue(payload));
			await waitFor(() => expect(postMock).toHaveBeenCalledTimes(1));
			const message = (postMock.mock.calls[0][1].body as { message: string }).message;
			expect(message).toContain(`URL: ${expectedUrl}`);
			expect(message).not.toContain(viewedHost);
			expect(resolvePreviewUrl).toHaveBeenCalledWith("host-1", "sess-1", payload.session.page.url);
			expect(previewUrl).not.toHaveBeenCalled();
		} finally {
			resolvePreviewUrl.mockRestore();
			previewUrl.mockRestore();
		}
	});

	it("clears the annotation delivery confirmation after two seconds", async () => {
		vi.useFakeTimers();
		try {
			const { result } = renderHook(() =>
				useBrowserAnnotationQueue({
					sessionId: "sess-1",
					navUrl: "http://localhost:5173/",
				}),
			);

			act(() => {
				result.current.enqueue(annotationPayload("Make this button blue."));
			});
			await act(async () => {
				await Promise.resolve();
				await Promise.resolve();
			});
			expect(result.current.status).toBe("sent");

			act(() => {
				vi.advanceTimersByTime(1_999);
			});
			expect(result.current.status).toBe("sent");

			act(() => {
				vi.advanceTimersByTime(1);
			});
			expect(result.current.status).toBe("idle");
		} finally {
			vi.useRealTimers();
		}
	});

	it("shows annotation send errors", async () => {
		postMock.mockResolvedValue({ error: { message: "Tallpine daemon is not ready." } });
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		renderPanel();

		act(() => {
			annotationSubmitListeners.forEach((listener) => listener(annotationPayload("Make this button blue.")));
		});

		expect(await screen.findByText("Tallpine daemon is not ready.")).toBeInTheDocument();
	});

	it("keeps a failed annotation queued so the user can retry it", async () => {
		postMock
			.mockResolvedValueOnce({ error: { message: "Tallpine daemon is not ready." } })
			.mockResolvedValueOnce({ data: {} });
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		renderPanel();

		act(() => {
			annotationSubmitListeners.forEach((listener) =>
				listener(annotationPayload("Keep my original annotation request.", { selector: "button#save" })),
			);
		});

		expect(await screen.findByText("Tallpine daemon is not ready.")).toBeInTheDocument();
		expect(postMock).toHaveBeenCalledTimes(1);

		await userEvent.click(screen.getByRole("button", { name: /retry annotation/i }));

		expect(await screen.findByText("Sent")).toBeInTheDocument();
		expect(postMock).toHaveBeenCalledTimes(2);
		const retryBody = postMock.mock.calls[1][1].body as { message: string };
		expect(retryBody.message).toContain("Keep my original annotation request.");
		expect(retryBody.message).toContain("button#save");
	});

	it("clears picking state when the page cancels annotation mode", async () => {
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		renderPanel();

		await userEvent.click(screen.getByRole("button", { name: /annotate/i }));
		expect(screen.getByText("Pick element")).toBeInTheDocument();

		act(() => {
			annotationCancelListeners.forEach((listener) => listener({ viewId: "42:sess-1", reason: "escape" }));
		});

		expect(screen.queryByText("Pick element")).not.toBeInTheDocument();
	});

	it("uses Tallpine orange for the active annotation status dot", async () => {
		hookState.navState = { ...hookState.navState, url: "http://localhost:5173/" };
		renderPanel();

		const annotateButton = screen.getByRole("button", { name: /annotate/i });
		await userEvent.click(annotateButton);

		expect(annotateButton.querySelector('span[aria-hidden="true"]')).toHaveClass("bg-status-needs-you-dot");
	});
});
