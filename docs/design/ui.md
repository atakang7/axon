# Axon UI Design Sheet

One runtime, many agents, many windows. Moving from phone to terminal to voice to Chrome should feel like staying inside the same sharp tool.

---

## 1. What Makes T3 Code Feel Sharp (Reference Notes)

Studied from `github.com/pingdotgg/t3code` (real desktop + mobile screenshots and `apps/web/src/index.css`, `packages/shared/src/themePalettes.ts`):

- **True neutral monochrome surfaces**: Near-black canvas (`#0a0a0a`) with subtle stepped surfaces (`#111111`, `#141414`) in dark mode; porcelain (`#fcfcfc`) with pure white cards (`#ffffff`) in light mode. No muddy blue-gray cast.
- **1px hairline borders over heavy shadows**: Separation comes from crisp `1px` borders (`#191919` dark / `#e4e4e7` light), not glow or heavy drop shadows.
- **Color is earned**: Almost everything is neutral monochrome. Hue is reserved for one primary action/focus accent and semantic state (live/ok, waiting for approval, error/refused).
- **Tight, scannable density**: Clean hierarchy between `11px` uppercase tracked eyebrow labels, `12px` muted metadata, `14px` primary content, and monospace for commands, paths, and IDs.
- **Unmistakable approval moment**: Dedicated `APPROVAL NEEDED` card with clear subject, monospace command/action, and three distinct action weights (primary solid blue, neutral bordered secondary, crimson-tinted decline).
- **Calm, duty-cycled motion**: Fast `150ms` decelerating transitions (`cubic-bezier(0.32, 0.72, 0, 1)`), subtle stepped pulse for working indicators, zero bounce.

Axon adopts this discipline with its own name, its own 4-point starburst emblem (`docs/public/favicon.svg`), and its own window surfaces.

---

## 2. Color Tokens (Dark & Light)

All surfaces support both dark and light where the platform allows (`prefers-color-scheme` on web/extension, `lipgloss.AdaptiveColor` in Terminal). Contrast meets WCAG AA (≥ 4.5:1 body text, ≥ 3:1 UI controls).

| Token | Role | Dark | Light |
|---|---|---|---|
| `--bg` | Canvas / app background | `#0a0a0a` | `#fcfcfc` |
| `--surface` | Cards, panels, rows | `#111111` | `#ffffff` |
| `--surface-raised` | Inputs, secondary buttons, hover | `#171717` | `#f4f4f5` |
| `--border` | 1px hairline dividers & card edges | `#222222` | `#e4e4e7` |
| `--border-strong` | Focused inputs, active frames | `#333333` | `#d4d4d8` |
| `--fg` | Primary text | `#f5f5f5` | `#18181b` |
| `--fg-muted` | Secondary labels, timestamps | `#8a8a93` | `#71717a` |
| `--fg-faint` | Placeholders, disabled text | `#52525b` | `#a1a1aa` |
| `--accent` | Primary action, active tab, focus ring | `#346bf1` | `#1b4ed8` |
| `--accent-fg` | Text on `--accent` | `#ffffff` | `#ffffff` |
| `--accent-surface` | Tinted accent background | `#121d38` | `#e8effe` |
| `--ok` | Live, connected, succeeded | `#22c55e` | `#15803d` |
| `--ok-surface` | Tinted success pill | `#0e2618` | `#ecfdf3` |
| `--warn` | Waiting for your yes, slow/no-signal | `#f59e0b` | `#b45309` |
| `--warn-surface` | Tinted approval / warning surface | `#2b1e08` | `#fef3c7` |
| `--bad` | Error, refused, decline, revoke | `#ef4444` | `#c10007` |
| `--bad-fg` | Readable red text on `--bad-surface` | `#ff6b70` | `#b91c1c` |
| `--bad-surface` | Tinted decline / error surface | `#2c1214` | `#fef2f2` |

---

## 3. Typography

- **Sans**: `-apple-system, BlinkMacSystemFont, "Inter", "Segoe UI", system-ui, sans-serif`
- **Mono**: `ui-monospace, "SF Mono", Menlo, Consolas, "Liberation Mono", monospace`
- **Tabular numbers**: `font-variant-numeric: tabular-nums` on counts, durations, costs, versions.
- **Scale**:
  - `11px` / `1.2` / `600` / `+0.06em` uppercase: eyebrow labels (`APPROVAL NEEDED`, section headers, badges).
  - `12px` / `1.4` / `400–500`: metadata, machine names, timestamps, keyboard hints.
  - `14px` / `1.45` / `400–500`: body copy, agent replies, list titles (`15px` on mobile).
  - `16px` / `1.3` / `600` / `-0.015em`: window titles; mobile inputs stay `>= 16px` so iOS never auto-zooms.

---

## 4. Spacing, Corners & Touch Targets

- **Grid**: `4px` base unit (`4 / 8 / 12 / 16 / 20 / 24`).
- **Padding**: `12px–14px` inside compact rows/cards, `16px` page gutters, `8px` button gaps.
- **Corners**: `6px` small badges/chips, `8px` buttons & controls, `10px` inputs, `12px` cards/panels, `9999px` status dots & pills.
- **Borders**: `1px solid var(--border)` everywhere.
- **Touch targets**: Minimum `44px` height on mobile buttons, tabs, and tappable rows.
- **Keyboard**: Visible `2px solid var(--accent)` focus-visible ring on every interactive control; full Tab / Enter / Escape navigation.

---

## 5. Motion

- **Interactive**: `150ms cubic-bezier(0.32, 0.72, 0, 1)` for color, border, opacity, transform.
- **Working indicator**: Calm `2s` stepped/eased opacity pulse (`1 -> 0.45 -> 1`).
- **Reduced motion**: Honor `@media (prefers-reduced-motion: reduce)` by disabling pulse/slide animations.

---

## 6. States Every Window Must Handle

| State | Visual Signature | Copy Tone |
|---|---|---|
| **Empty** | Quiet centered or subtle bordered card, muted icon/glyph, one-line hint. | Calm, direct ("No active agents. Send a job below.") |
| **Loading** | Subtle skeleton or `Connecting…` / `Checking…` with faint dot. | Brief, present participle |
| **Working** | `--ok` or `--accent` pulsing dot, live step text in mono/muted. | Shows current step, never generic spinner alone |
| **Waiting for your yes** | `--warn` accent border + `--warn-surface` badge (`APPROVAL NEEDED`), who asks, exact action in mono, machine name, and `Once` / `Always` / `No` actions. | Understood in 2 seconds on a phone |
| **Refused** | `--bad` muted badge / notice (`Refused` / `Declined`), non-destructive state. | Plain fact ("Declined" or daemon's refusal reason) |
| **Offline** | `--fg-muted` hollow/dim dot, subtle banner or status pill (`Offline`), clear retry/reconnect cue. | Honest about disconnection, auto-recovers |
| **Error** | `--bad-surface` card with `--bad` 1px border and `--bad-fg` text. | Exact error message, escaped |

---

## 7. The Permission Moment (2-Second Rule)

Every permission prompt across Mobile and Terminal answers four things at a glance:
1. **Who asks** — agent name (bold)
2. **On which machine** — machine badge in mono (when known)
3. **What exactly** — exact command, path, or action in a monospace block
4. **Choices** — three unmistakable actions:
   - **Once** — primary solid `--accent` button (fastest safe default)
   - **Always** — neutral `--surface-raised` bordered button
   - **No** — `--bad-surface` tinted button with `--bad-fg` text

Untrusted text (agent names, commands, paths, IDs, machine names, errors) is always HTML-escaped and passed via `data-*` attributes, never interpolated into inline handlers.

---

## 8. Surface Mapping

1. **Axon Mobile (`mobile/app.html`)**: Full dark + light CSS tokens, Axon starburst mark in sticky header, segmented control tabs with live badge, T3-inspired agent rows, dedicated 2-second approval cards, clear Access rules & members view, docked composer with safe-area padding, all 7 states.
2. **Axon Terminal (`apps/terminal/` & `apps/terminal/ui/theme.go`)**: New default `axon` monochrome + cobalt theme matching these tokens (existing themes preserved as optional choices), crisp 1px rounded borders, restrained pills, clean tool rails, high-contrast status bar and permission/error/offline notices.
3. **Axon Voice HUD (`apps/voice/hud_windows.go`, `apps/voice/hud_paint_windows.go`)**: Retains the signature textless layered particle orb, tuned to Axon's crisp palette: refined emerald/teal for live listen/speak/work, crisp cobalt-cyan for thinking/transcribing, `--warn` amber for no-signal/strain, `--bad` crimson for error, cleaner silhouette and contrast on both dark and light desktops.
4. **Axon Chrome Tools (`apps/chrome/popup.html`, `popup.js`)**: Dark + light tokens, Axon starburst header, crisp status pill (connecting / connected / offline / error), active isolated tab count, clean full-width Reconnect button.

---

## 9. Needs a Decision

Items that would improve the UX further but require new backend/protocol behavior (left untouched in this pass):

- **Machine name on relay questions**: `/v1/relay/questions` currently carries `agent`, `question_id`, and `params.toolCall.title`; surfacing the originating machine name directly on each question payload would let Mobile always display "on `<machine>`" even when controlling multiple machines. (Today Mobile can show the connected daemon's machine name from `/v1/rules`.)
- **Biometric / PIN confirmation for "Always" and rule changes on Mobile**: Piece 20 notes WebAuthn / OS lock confirmation for `allow_always` and settings; currently uses `confirm()` or direct tap.
- **Voice HUD "waiting for your yes" state**: Adding a dedicated `hudWaiting` state pushed from the daemon when `pc-helper` is blocked on a permission question would let the Voice orb show an amber waiting ring until answered.
