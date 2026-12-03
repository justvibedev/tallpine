import { createBrowserAnnotationSession, type BrowserAdjustmentProperty, type BrowserAnnotationSession, type BrowserAnnotationTheme } from "../shared/browser-annotations";
import { type AnnotationRectLike } from "../shared/browser-annotation-overlay";

export type AdjustmentLockName = "ratio" | "paddingHorizontal" | "paddingVertical" | "marginHorizontal" | "marginVertical";

export const emptyAdjustmentLocks = () => ({ ratio: false, paddingHorizontal: false, paddingVertical: false, marginHorizontal: false, marginVertical: false, ratioValue: 0 });

export const ADJUST_MODE_ENABLED = true;

export const PROMPT_GUTTER = 14;

export const PROMPT_GAP = 10;

export const COMMENT_WIDTH = 320;

export const ADJUSTMENT_WIDTH = 320;

/** Smallest the card may shrink to before it starts scrolling its panel. */
export const ADJUSTMENT_MIN_HEIGHT = 180;

/**
 * Composer expand/collapse curve. A decelerating ease keeps the edge the card
 * shares with the element glued in place while the panel settles; the previous
 * symmetric ease-in-out spent its first third barely moving and then lurched.
 */
export const COMPOSER_TRANSITION_EASE: [number, number, number, number] = [0.22, 1, 0.36, 1];

export const COMPOSER_OPEN_MS = 0.3;

export const COMPOSER_CLOSE_MS = 0.22;

export const SPACING_SECTION_MS = 0.22;

export const spacingSectionAnimations = new WeakMap<HTMLElement, { stop: () => void }>();

export const COMMENT_TEXTAREA_MIN_HEIGHT = 20;

export const COMMENT_MAX_HEIGHT = 360;

/** Keep in sync with overlayStyles --pad / --gap / --control / --radius. */
export const COMPOSER_PAD = 8;

export const COMPOSER_GAP = 8;

/** Match browser tab bar icon buttons (--size-control-md / --radius-md). */
export const COMPOSER_CONTROL = 28;

const COMPOSER_CONTROL_RADIUS = 8;

export const COMPOSER_RADIUS = COMPOSER_CONTROL_RADIUS;

/** Concentric outer radius: inner control radius + container padding. */
export const COMPOSER_OUTER_RADIUS = COMPOSER_CONTROL_RADIUS + COMPOSER_PAD;

export const COMMENT_CHROME_VERTICAL = COMPOSER_PAD * 2;

/** Icon for the adjust/options control: palette | sliders | sliders-horizontal | sparkles | settings */
export const ADJUST_ICON = "palette" as const;

export const MARKDOWN_TARGETS =
	"h1, h2, h3, h4, h5, h6, p, ul, ol, li, blockquote, pre, table, th, td, figure, figcaption, img, hr, details, summary";

/** Mutable overlay state shared by the annotate-preload modules. */
type AnnotatePreloadState = {
	enabled: boolean;
	session: BrowserAnnotationSession;
	hoveredElement: Element | null;
	selectedElement: Element | null;
	host: HTMLDivElement | null;
	shadow: ShadowRoot | null;
	theme: BrowserAnnotationTheme;
	showingOriginal: boolean;
	adjustmentBaseline: WeakMap<Element, Map<BrowserAdjustmentProperty, string>>;
	editableTextTargets: WeakMap<Element, Text>;
	composerAnchorRect: AnnotationRectLike | null;
	adjustmentLocks: ReturnType<typeof emptyAdjustmentLocks>;
	nextLocalId: number;
	screenshotNoticeTimer: ReturnType<typeof setTimeout> | null;
	adjustmentPanelAnimation: { stop: () => void } | null;
	/** While true the panel animation owns the card's edge, so a scroll, resize or
	 *  input event mid-flight must not re-anchor the composer underneath it. */
	composerPanelAnimating: boolean;
};

export const state: AnnotatePreloadState = {
	enabled: false,
	session: createBrowserAnnotationSession(window.location.href, document.title || undefined),
	hoveredElement: null,
	selectedElement: null,
	host: null,
	shadow: null,
	theme: {},
	showingOriginal: false,
	adjustmentBaseline: new WeakMap<Element, Map<BrowserAdjustmentProperty, string>>(),
	editableTextTargets: new WeakMap<Element, Text>(),
	composerAnchorRect: null,
	adjustmentLocks: emptyAdjustmentLocks(),
	nextLocalId: 0,
	screenshotNoticeTimer: null,
	adjustmentPanelAnimation: null,
	composerPanelAnimating: false,
};
