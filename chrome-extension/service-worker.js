/* Axon Browser Bridge — Manifest V3 Service Worker
 *
 * Uses ONLY standard Chrome Extension APIs (tabs, tabGroups, scripting, storage, alarms).
 * Uses chrome.debugger (like Claude in Chrome) only for trusted input and
 * screenshots in background tabs, so it never activates tabs or steals focus.
 * Strictly isolates all agent tabs inside named Chrome Tab Groups ("Axon" / "Axon · Mentor")
 * and refuses access to personal tabs outside those groups.
 *
 * The scripts in worker/ share one scope, one concern each. They load in this order.
 */

importScripts(
  "worker/state.js",
  "worker/groups.js",
  "worker/tabs.js",
  "worker/leases.js",
  "worker/cdp.js",
  "worker/page-load.js",
  "worker/page-changes.js",
  "worker/pointer.js",
  "worker/brother-tab.js",
  "worker/commands.js",
  "worker/session-commands.js",
  "worker/tab-commands.js",
  "worker/media-commands.js",
  "worker/snapshot-commands.js",
  "worker/input-commands.js",
  "worker/fill-commands.js",
  "worker/page-commands.js",
  "worker/judge-page.js",
  "worker/judge-commands.js",
  "worker/hub.js",
);
