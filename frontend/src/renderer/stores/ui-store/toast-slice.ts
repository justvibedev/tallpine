import type { StateCreator } from "zustand";
import type { UiState } from "../ui-store";

/** App-wide toasts. */
export type ToastSlice = Pick<
	UiState,
	| "globalToasts"
	| "globalToast"
	| "globalToastSequence"
	| "showGlobalToast"
	| "dismissGlobalToast"
	| "clearGlobalToast"
>;

export const createToastSlice: StateCreator<UiState, [], [], ToastSlice> = (set) => ({
	globalToasts: [],
	globalToast: null,
	globalToastSequence: 0,
	showGlobalToast: (title, body, style) =>
		set((state) => {
			const nonce = state.globalToastSequence + 1;
			const options = typeof style === "object" ? style : undefined;
			const tone = options?.tone ?? (style === "error" || style === "info" ? style : "info");
			const placement = options?.placement ?? (style === "top-center" || style === "bottom-right" ? style : "bottom-right");
			const toast = { title, body, tone, placement, nonce, ...options };
			const globalToasts = toast.dedupeKey
				? state.globalToasts.filter((existing) => existing.dedupeKey !== toast.dedupeKey)
				: state.globalToasts;
			return { globalToast: toast, globalToasts: [...globalToasts, toast], globalToastSequence: nonce };
		}),
	dismissGlobalToast: (nonce) =>
		set((state) => ({
			globalToasts: state.globalToasts.filter((toast) => toast.nonce !== nonce),
			globalToast: state.globalToast?.nonce === nonce ? null : state.globalToast,
		})),
	clearGlobalToast: () => set({ globalToast: null, globalToasts: [], globalToastSequence: 0 }),
});
