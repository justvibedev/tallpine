import geistLatinWoff2 from "@fontsource-variable/geist/files/geist-latin-wght-normal.woff2?inline";
import geistMonoLatinWoff2 from "@fontsource-variable/geist-mono/files/geist-mono-latin-wght-normal.woff2?inline";
import { COMPOSER_CONTROL, COMPOSER_GAP, COMPOSER_OUTER_RADIUS, COMPOSER_PAD, COMPOSER_RADIUS, state } from "./state";

function decodeBase64Font(dataUri: string): ArrayBuffer {
	const binary = atob(dataUri.slice(dataUri.indexOf(",") + 1));
	const bytes = new Uint8Array(binary.length);
	for (let index = 0; index < binary.length; index += 1) bytes[index] = binary.charCodeAt(index);
	return bytes.buffer;
}

export function registerFonts(root: ShadowRoot): void {
	if (typeof FontFace === "undefined") return;
	const set = (root as ShadowRoot & { fonts?: FontFaceSet }).fonts ?? document.fonts;
	const sans = new FontFace("Geist Variable", decodeBase64Font(geistLatinWoff2), { weight: "100 900" });
	const mono = new FontFace("Geist Mono Variable", decodeBase64Font(geistMonoLatinWoff2), { weight: "100 900" });
	set.add(sans); set.add(mono); void sans.load(); void mono.load();
}

export function overlayStyles(): string {
	const vars = {
		background: state.theme.background ?? "oklch(0.210 0.002 250)",
		foreground: state.theme.foreground ?? "oklch(0.970 0.002 250)",
		muted: state.theme.muted ?? "oklch(0.295 0.002 250)",
		mutedForeground: state.theme.mutedForeground ?? "oklch(0.720 0.002 250)",
		border: state.theme.border ?? "oklch(1 0 0 / 10%)",
		accent: state.theme.accent ?? "oklch(0.900 0.002 250)",
		accentForeground: state.theme.accentForeground ?? "oklch(0.210 0.002 250)",
		destructive: state.theme.destructive ?? "oklch(0.704 0.191 22.216)",
	};
	// Mirror renderer Button/Input chrome: 8px radius, 28px controls, equal 8px padding,
	// Geist sans everywhere except code-like CSS values (px / hex).
	return `
		:host{
			all:initial;
			--bg:${vars.background};
			--fg:${vars.foreground};
			--muted:${vars.muted};
			--muted-fg:${vars.mutedForeground};
			--border:${vars.border};
			--accent:${vars.accent};
			--accent-fg:${vars.accentForeground};
			--danger:${vars.destructive};
		--radius:${COMPOSER_RADIUS}px;
		--control:${COMPOSER_CONTROL}px;
		--pad:${COMPOSER_PAD}px;
		--gap:${COMPOSER_GAP}px;
		/* The adjustment panel and its rules are offset from their box by the
		   divider gap plus its hairline; sizing maths has to subtract both. */
		--panel-chrome:calc(var(--gap) + 1px);
		font-family:"Geist Variable",system-ui,sans-serif;
		color:var(--fg);
	}
		.hover{
			position:fixed;box-sizing:border-box;border:2px solid #4d8dff;border-radius:var(--radius);
			background:rgba(77,141,255,.10);pointer-events:none;
			transition:left 180ms ease,top 180ms ease,width 180ms ease,height 180ms ease;
		}
		.hover--tracking{transition:none}
		.marker{
			position:fixed;width:20px;height:20px;border:2px solid var(--bg);border-radius:50%;
			background:#74b98a;color:#101512;padding:0;
			font:600 10px/1 "Geist Variable",system-ui,sans-serif;font-variant-numeric:tabular-nums;
			pointer-events:auto;box-shadow:0 2px 8px rgba(0,0,0,.28);cursor:pointer;
		}
		button{
			display:inline-flex;height:var(--control);align-items:center;justify-content:center;
			border:1px solid transparent;border-radius:var(--radius);background:var(--muted);color:var(--fg);
			padding:0 10px;font:400 12px/1 "Geist Variable",system-ui,sans-serif;cursor:pointer;
			transition:background-color 120ms ease,border-color 120ms ease,color 120ms ease,opacity 120ms ease;
		}
		button:hover{background:color-mix(in oklch,var(--muted) 88%,var(--fg))}
		button:disabled{opacity:.5;cursor:default}
		button:focus-visible{outline:none;box-shadow:inset 0 0 0 2px var(--accent)}
		.primary{background:var(--accent);color:var(--accent-fg)}
		.primary:hover{background:color-mix(in oklch,var(--accent) 88%,var(--fg))}
		.danger{color:var(--danger)}
		button svg{width:14px;height:14px;fill:none;stroke:currentColor;stroke-width:1.8;stroke-linecap:round;stroke-linejoin:round}
		.composer{
			position:fixed;box-sizing:border-box;border:1px solid var(--border);
			border-radius:${COMPOSER_OUTER_RADIUS}px;
			background:var(--bg);color:var(--fg);
			box-shadow:0 8px 28px rgba(0,0,0,.32);pointer-events:auto;font-size:12px;overflow:hidden;
			container-type:inline-size;
		}
		/* Equal insets: the trailing control sits as close to the edge as the
		   palette control does at the leading edge. */
		.composer--comment{padding:var(--pad) 10px}
		.composer-input-row{display:flex;min-width:0;align-items:flex-start;gap:var(--gap)}
		.adjust-button{
			transform-origin:center;
			transition:background-color 120ms ease,color 120ms ease,opacity 120ms ease,transform 120ms ease;
		}
		.adjust-button:not(:disabled):active{transform:scale(0.98)}
		.adjust-button{
			width:var(--control);height:var(--control);flex:0 0 var(--control);align-self:flex-start;
			border:0;border-radius:var(--radius);background:transparent;color:var(--muted-fg);padding:0;
		}
		.adjust-button:hover,.adjust-button--active{background:var(--muted);color:var(--fg)}
		.adjust-button svg{width:16px;height:16px}
		/* Trailing twin of the palette control: the same 28px ghost box and hover,
		   because the two are the composer's only two controls. */
		.add-button{
			width:var(--control);height:var(--control);flex:0 0 var(--control);align-self:flex-start;
			border:0;border-radius:var(--radius);background:transparent;color:var(--muted-fg);padding:0;
			transform-origin:center;
			transition:background-color 120ms ease,color 120ms ease,opacity 120ms ease,transform 120ms ease;
		}
		.add-button:not(:disabled):hover{background:var(--muted);color:var(--fg)}
		.add-button:not(:disabled):active{transform:scale(0.98)}
		.add-button:disabled{background:transparent}
		.add-button svg{width:16px;height:16px}
		.composer-note{
			display:block;box-sizing:border-box;min-width:0;flex:1;resize:none;
			border:0;background:transparent;color:var(--fg);caret-color:var(--fg);
			padding:0;margin:0;font:400 13px/20px "Geist Variable",system-ui,sans-serif;outline:none;
			overflow-y:hidden;scrollbar-width:none;
		}
		/* Labels are chrome, not content: dragging across the panel must not start
		   a text selection. Field values and the note stay selectable. */
		.element-header,.field-label,.panel-section summary{
			user-select:none;-webkit-user-select:none;
		}
		.composer--comment .composer-note{height:20px;min-height:20px;padding-top:4px}
		.composer-note::-webkit-scrollbar,.property-textarea::-webkit-scrollbar,.adjustment-scroll::-webkit-scrollbar{display:none}
		.composer-note::placeholder{color:var(--muted-fg)}
		textarea:focus,input:focus,select:focus{outline:none}
		/* Same box as the comment composer: the card keeps its padding on both
		   sides, so switching modes never resizes it out from under the row. */
		.composer--adjustment{display:flex;flex-direction:column;padding:var(--pad) 0}
		.composer--adjustment .composer-input-row{flex:0 0 auto;align-items:flex-start;padding:0 10px}
		.composer--adjustment .composer-note{max-height:52px;padding:4px 0 0}
		.adjustment-panel{position:relative;overflow:hidden;height:0;flex:0 0 auto}
		.adjustment-panel-inner{display:flex;flex-direction:column;min-height:0;border-top:1px solid var(--border);margin-top:var(--gap)}
		/* Fades the edge the content runs past, where the scrollbar would be. */
		.adjustment-panel::before,.adjustment-panel::after{
			content:"";position:absolute;inset-inline:0;height:16px;pointer-events:none;
			opacity:0;transition:opacity 150ms ease-out;
		}
		.adjustment-panel::before{top:0;background:linear-gradient(to bottom,var(--bg),transparent)}
		.adjustment-panel::after{bottom:0;background:linear-gradient(to top,var(--bg),transparent)}
		.adjustment-panel[data-cue~="top"]::before{opacity:1}
		.adjustment-panel[data-cue~="bottom"]::after{opacity:1}
		/* Opened upwards: the input row stays glued to the element's top edge and
		   the panel grows away from it, so the row never travels across the page. */
		.composer--adjustment.composer--above{flex-direction:column-reverse}
		.composer--adjustment.composer--above .adjustment-panel{display:flex;flex-direction:column;justify-content:flex-end}
		.composer--adjustment.composer--above .adjustment-panel-inner{
			flex:0 0 auto;border-top:0;border-bottom:1px solid var(--border);
			margin-top:0;margin-bottom:var(--gap);
		}
		.adjustment-scroll{min-height:0;flex:1 1 auto;overflow-y:auto;scrollbar-width:none}
		.element-header{
			display:flex;flex:0 0 auto;align-items:baseline;justify-content:space-between;gap:8px;
			border-bottom:1px solid var(--border);
			padding:var(--pad);font-size:12px;
		}
		.element-kind{flex:0 0 auto;font-weight:600}
		.element-text{
			min-width:0;overflow:hidden;color:var(--muted-fg);font-weight:400;
			text-overflow:ellipsis;white-space:nowrap;
		}
		.adjustment-group{
			display:flex;flex-direction:column;gap:var(--gap);
			border-bottom:1px solid var(--border);padding:var(--pad);
		}
		/* One grid for every row: two field boxes and a trailing action cell, so
		   fields, values and link buttons all land on the same edges. */
		.panel-row{
			display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr) var(--control);
			align-items:center;gap:var(--gap);min-height:var(--control);
		}
		/* Only a row that actually carries a lock reserves the trailing cell.
		   Without this, every other row left the control column empty and the
		   fields stopped short of the card's right edge. */
		.panel-row:not(:has(.link-button)){grid-template-columns:minmax(0,1fr) minmax(0,1fr)}
		.field{
			display:grid;grid-template-columns:40px minmax(0,1fr) auto;
			align-items:center;gap:4px;box-sizing:border-box;
			min-width:0;height:var(--control);padding-inline:10px;
			border-radius:var(--radius);background:color-mix(in oklch,var(--muted) 70%,transparent);
			transition:background-color 120ms ease,box-shadow 120ms ease;
		}
		.field--wide{grid-column:span 2}
		.field:hover{background:color-mix(in oklch,var(--muted) 88%,transparent)}
		.field:focus-within{box-shadow:inset 0 0 0 1px var(--accent)}
		.field-leading{position:relative;display:flex;align-items:center;min-width:0;gap:6px}
		.field-label{
			min-width:0;overflow:hidden;color:var(--muted-fg);
			font:500 10px/1 "Geist Variable",system-ui,sans-serif;
			text-overflow:ellipsis;white-space:nowrap;user-select:none;
			transition:opacity 120ms ease;
		}
		.field input,.field select,.property-textarea{
			box-sizing:border-box;min-width:0;width:100%;height:var(--control);
			border:0;border-radius:0;background:transparent;color:var(--fg);
			padding:0;font:400 12px/17px "Geist Variable",system-ui,sans-serif;
		}
		.field input[data-unit]{font:400 12px/17px "Geist Mono Variable",ui-monospace,monospace;font-variant-numeric:tabular-nums}
		.field select{padding-right:2px;font-size:12px}
		.unit{
			color:var(--muted-fg);user-select:none;
			font:400 10px/1 "Geist Mono Variable",ui-monospace,monospace;font-variant-numeric:tabular-nums;
		}
		.field--content{align-items:start;height:auto;padding-block:6px}
		.field--content .field-leading{padding-top:4px}
		.property-textarea{
			height:46px;resize:none;padding:0;scrollbar-width:none;
		}
		.field input.color-picker{
			width:24px;height:24px;border:0;border-radius:5px;
			background:transparent;padding:3px;overflow:hidden;cursor:pointer;
		}
		.color-picker::-webkit-color-swatch-wrapper{padding:0}
		.color-picker::-webkit-color-swatch{border:1px solid var(--border);border-radius:4px}
		.color-value{
			min-width:0;overflow:hidden;color:var(--fg);
			font:400 10px/1 "Geist Mono Variable",ui-monospace,monospace;font-variant-numeric:tabular-nums;
			text-overflow:ellipsis;white-space:nowrap;
		}
		/* A changed field swaps its label for its reset, in place. */
		.field-reset{
			position:absolute;inset-inline-start:0;top:50%;
			display:inline-flex;width:24px;height:24px;align-items:center;justify-content:center;
			border:0;border-radius:6px;background:transparent;color:var(--fg);padding:0;
			opacity:0;pointer-events:none;transform:translateY(-50%) scale(0.25);
			transition:opacity 120ms ease,transform 120ms ease,background-color 120ms ease;
		}
		.field-reset svg{width:12px;height:12px}
		.field-reset--on{pointer-events:auto}
		.field:has(.field-reset--on) .field-label{color:var(--fg)}
		/* Swap only when the reset is the thing under the pointer or the keyboard
		   focus, so the property's name stays on screen while the value is typed. */
		.field:has(.field-reset--on):hover .field-label,
		.field:has(.field-reset--on:focus-visible) .field-label{opacity:0}
		.field:has(.field-reset--on):hover .field-reset,
		.field-reset--on:focus-visible{opacity:1;transform:translateY(-50%) scale(1)}
		.field-reset--on:active{opacity:1;transform:translateY(-50%) scale(0.96)}
		.field-reset--on:hover{background:var(--muted)}
		/* The lock is the same ghost control as the composer's icon buttons: no
		   border, muted glyph, muted fill on hover or while locked, and the same
		   press scale and transition. */
		.link-button{
			width:var(--control);height:var(--control);
			border:0;border-radius:var(--radius);
			background:transparent;color:var(--muted-fg);padding:0;
			transform-origin:center;
			transition:background-color 120ms ease,color 120ms ease,opacity 120ms ease,transform 120ms ease;
		}
		.link-button:not(:disabled):hover,.link-button--active{background:var(--muted);color:var(--fg)}
		.link-button:not(:disabled):active{transform:scale(0.98)}
		.link-button svg{width:16px;height:16px}
		/* Collapsible section: the same pattern for Padding, Margin and Layout. */
		/* Sections take the same inset as the groups, so every row in the panel
		   shares one gutter and the heading sits on its edge. */
		.panel-section{border-bottom:1px solid var(--border);padding:0 var(--pad)}
		.panel-section summary{
			display:flex;align-items:center;justify-content:space-between;gap:var(--gap);
			cursor:pointer;color:var(--muted-fg);font-size:12px;font-weight:500;
			padding:var(--pad) 0;list-style:none;user-select:none;
			transition:color 120ms ease;
		}
		.panel-section summary:hover{color:var(--fg)}
		.panel-section summary::-webkit-details-marker{display:none}
		.panel-section summary::after{
			content:"›";flex:0 0 auto;font-size:16px;line-height:13px;
			transform:rotate(90deg);transition:transform 120ms ease;
		}
		.panel-section[open] summary::after{transform:rotate(-90deg)}
		/* The animated box carries no padding or margin of its own: anything outside
		   the animated height stays put while the group opens, which reads as a
		   snap. The bottom gap lives on the last row instead, so it animates too. */
		.section-body{display:flex;flex-direction:column;gap:var(--gap);overflow:hidden}
		.section-body>.panel-row:last-child{margin-bottom:var(--pad)}
		/* The card fits two fields side by side down to ~300px; anything narrower
		   (a slim browser pane, 200% zoom) stacks the pair so the label, the value
		   and the swatch each keep their room instead of clipping.
		   The query measures the card's *content* box, so it has to clear the 320
		   card minus its 1px borders with room to spare — at 318 the default card
		   matched and the paired layout never applied at all. */
		@container (max-width:296px){
			.panel-row{grid-template-columns:minmax(0,1fr) auto}
			/* Stacked rows keep the field at its own width, lock or no lock. */
			.panel-row:not(:has(.link-button)){grid-template-columns:minmax(0,1fr) auto}
			.field{grid-column:1}
			.field--wide{grid-column:1}
		}
		.screenshot-notice{
			position:fixed;left:50%;top:55px;transform:translateX(-50%);
			border:1px solid var(--border);border-radius:var(--radius);background:var(--bg);color:var(--fg);
			padding:var(--pad) 12px;box-shadow:0 8px 22px rgba(0,0,0,.28);
			font:400 12px/1 "Geist Variable",system-ui,sans-serif;pointer-events:none;
		}
		:host([data-original]) .hover,:host([data-original]) .marker,:host([data-original]) .composer{visibility:hidden}
		@media(prefers-reduced-motion:reduce){*{transition:none!important}}
	`;
}
