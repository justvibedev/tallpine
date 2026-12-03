import { PRODUCT_NAME } from "../shared/brand";
// A tray-only catalog: importing the renderer's English catalog would put it
// all into main.js. Regenerate with `node scripts/sync-tray-catalog.mjs`.
import { trayCatalog, type TrayMessageKey } from "./tray-catalog.generated";

export type TrayPluralKey = TrayMessageKey extends infer Key extends string
	? Key extends `${infer Base}_${"one" | "other"}`
		? Base
		: never
	: never;

/** Main-process copy (the tray menu and the native agent dialogs). The app is English only. */
export type TrayText = {
	t(key: TrayMessageKey, vars?: Record<string, string | number>): string;
	plural(base: TrayPluralKey, count: number): string;
};

function format(template: string, vars: Record<string, string | number>): string {
	return template.replace(/\{\{(\w+)\}\}/g, (match, key: string) => String(vars[key] ?? match));
}

export function trayText(): TrayText {
	const catalog: Record<TrayMessageKey, string> = trayCatalog;
	const t = (key: TrayMessageKey, vars?: Record<string, string | number>): string =>
		format(catalog[key] ?? key, { brand: PRODUCT_NAME, ...vars });
	return {
		t,
		plural: (base, count) => t((count === 1 ? `${base}_one` : `${base}_other`) as TrayMessageKey, { count }),
	};
}
