// Type declarations for check-i18n-keys.mjs (a node lint script, also imported by tests).
export declare const DYNAMIC_KEYS: ReadonlyArray<readonly [pattern: string, builtBy: string]>;
export declare const CONTEXTS: ReadonlyArray<readonly [context: string, passedBy: string]>;
export declare const SOURCE_ROOTS: readonly string[];
export declare function repoTokens(repoRoot?: string): Set<string>;
export declare function quotedTokens(texts: Iterable<string>): Set<string>;
export declare function findUnusedKeys(
	catalog: Record<string, unknown>,
	tokens: ReadonlySet<string>,
	dynamicKeys?: ReadonlyArray<readonly [string, string]>,
	contexts?: ReadonlyArray<readonly [string, string]>,
): { unused: string[]; stalePatterns: string[] };
export declare function expectedNamespace(key: string, files: ReadonlySet<string>): string;
export declare function misplacedKeys(dir?: string): string[];
