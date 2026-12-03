import { filesDiffStyleStorageKey } from "./storage-keys";

/** Whether the Files diff was last shown split (side by side) rather than unified. */
export function readStoredFilesDiffSplit(): boolean {
	return window.localStorage.getItem(filesDiffStyleStorageKey) === "split";
}

export function storeFilesDiffSplit(split: boolean): void {
	window.localStorage.setItem(filesDiffStyleStorageKey, split ? "split" : "unified");
}
