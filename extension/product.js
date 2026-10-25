/* VS Code owns the process; this view owns only navigation and rendering. */
const app = document.querySelector('.app');
const main = document.querySelector('main');
const originalMessage = renderMessage;
const originalSheet = renderSheet;
let activeView = savedView.activeView === 'activity' ? 'activity' : 'conversation';
let eventFilter = 'all', eventQuery = '', returnFocus = null;
let threadFrame = 0, eventFrame = 0, forceScroll = false, previousStatus = '';
const nav = div('product-nav'); nav.setAttribute('role', 'tablist'); nav.setAttribute('aria-label', 'Workspace views');
const conversationTab = button('Conversation', 'product-tab'); conversationTab.id = 'conversationTab';
const activityTab = button('Activity', 'product-tab'); activityTab.id = 'activityTab';
for (const [tab, panel] of [[conversationTab, 'thread'], [activityTab, 'eventView']]) {
  tab.setAttribute('role', 'tab'); tab.setAttribute('aria-controls', panel); nav.append(tab);
}
const runtimeStrip = div('runtime-strip'); runtimeStrip.setAttribute('aria-label', 'Runtime summary');
els.header.after(nav, runtimeStrip);
const errorBanner = document.createElement('section'); errorBanner.className = 'runtime-error hidden'; errorBanner.setAttribute('role', 'alert');
const errorText = document.createElement('p'); const retry = button('Reconnect', 'secondary'); retry.onclick = () => post('restart');
errorBanner.append(errorText, retry); app.insertBefore(errorBanner, main);
const eventView = document.createElement('section'); eventView.id = 'eventView'; eventView.className = 'view event-view hidden';
eventView.setAttribute('role', 'tabpanel'); eventView.setAttribute('aria-labelledby', 'activityTab'); eventView.tabIndex = 0; main.append(eventView);
const toolbar = div('event-toolbar'); const eventSearch = document.createElement('input');
eventSearch.type = 'search'; eventSearch.placeholder = 'Search activity'; eventSearch.setAttribute('aria-label', 'Search runtime events');
const openJournal = button('Open log', 'secondary'); openJournal.onclick = () => post('openEventLog');
const filters = div('event-filters'); filters.setAttribute('role', 'group'); filters.setAttribute('aria-label', 'Filter runtime events');
toolbar.append(eventSearch, openJournal, filters);
const eventNote = div('event-note'); const eventList = document.createElement('ol'); eventList.className = 'event-list'; eventList.setAttribute('aria-label', 'Runtime activity, oldest first');
eventView.append(toolbar, eventNote, eventList);
const jumpLatest = button('↓ Latest', 'jump-latest hidden'); jumpLatest.onclick = () => { els.thread.scrollTop = els.thread.scrollHeight; jumpLatest.classList.add('hidden'); }; main.append(jumpLatest);
const announcer = div('sr-only'); announcer.setAttribute('role', 'status'); announcer.setAttribute('aria-live', 'polite'); announcer.setAttribute('aria-atomic', 'true'); document.body.append(announcer);
const skip = document.createElement('a'); skip.href = '#prompt'; skip.className = 'skip-link'; skip.textContent = 'Skip to message'; skip.onclick = e => { e.preventDefault(); setView('conversation', true); }; document.body.prepend(skip);
const help = document.querySelector('.composer-hint'); help.id = 'composerHelp'; help.textContent = 'Enter to send · Shift+Enter for a new line'; els.prompt.setAttribute('aria-describedby', help.id);
els.send.setAttribute('aria-label', 'Send message'); els.stop.setAttribute('aria-label', 'Stop current turn');
els.sheet.setAttribute('role', 'dialog'); els.sheet.setAttribute('aria-modal', 'true'); els.sheet.setAttribute('aria-label', 'Cortex controls'); els.sheet.tabIndex = -1;
els.thread.setAttribute('role', 'tabpanel'); els.thread.setAttribute('aria-labelledby', conversationTab.id); els.thread.tabIndex = 0;
els.chats.setAttribute('aria-label', 'Saved conversations'); main.setAttribute('aria-label', 'Cortex workspace');
const chatSearch = document.createElement('input'); chatSearch.type = 'search'; chatSearch.className = 'search'; chatSearch.placeholder = 'Search chats'; chatSearch.setAttribute('aria-label', 'Search saved conversations');
const chatList = div('chat-list'); els.chats.replaceChildren(chatSearch, chatList); chatSearch.oninput = () => renderChats();
const labels = { runtime_ready:'Runtime connected', session_start:'Session started', session_end:'Session ended', user_input:'Message submitted', turn_start:'Turn started', api_call:'Model request', token:'Response stream', reasoning:'Reasoning stream', assistant_end:'Response completed', tool_arg_delta:'Tool input stream', tool_call:'Tool started', tool_result:'Tool completed', tool_error:'Tool failed', usage:'Token usage', turn_end:'Turn ended', prune_start:'Context pruning started', prune_end:'Context pruning completed', info:'Runtime notice', error:'Runtime error', turn_complete:'Turn complete', turn_cancelled:'Turn stopped', turn_failed:'Turn failed' };
const groupOf = e => /error|failed/.test(e.kind) ? 'errors' : /^tool_/.test(e.kind) ? 'tools' : /prune/.test(e.kind) ? 'context' : /token|reasoning|assistant|api_call|usage/.test(e.kind) ? 'model' : 'session';
for (const [key, label] of [['all','All'], ['tools','Tools'], ['model','Model'], ['context','Context'], ['session','Session'], ['errors','Errors']]) {
  const b = button(label, 'filter'); b.dataset.filter = key; b.setAttribute('aria-pressed', String(key === eventFilter));
  b.onclick = () => { eventFilter = key; for (const item of filters.children) item.setAttribute('aria-pressed', String(item.dataset.filter === key)); renderEvents(); }; filters.append(b);
}
eventSearch.oninput = () => { eventQuery = eventSearch.value.toLowerCase(); renderEvents(); };
function persistView() { vscode.setState?.({ page, activeView, draft: els.prompt.value }); }
els.prompt.addEventListener('input', persistView);
function setView(view, focus = false) { activeView = view; page = 'thread'; render(); if (focus) (view === 'activity' ? eventSearch : els.prompt).focus(); }
conversationTab.onclick = () => setView('conversation'); activityTab.onclick = () => setView('activity');
nav.onkeydown = e => { if (!['ArrowLeft','ArrowRight','Home','End'].includes(e.key)) return; e.preventDefault(); const view = e.key === 'Home' ? 'conversation' : e.key === 'End' ? 'activity' : activeView === 'activity' ? 'conversation' : 'activity'; setView(view); (view === 'activity' ? activityTab : conversationTab).focus(); };
function announce(text) { if (text === previousStatus) return; previousStatus = text; announcer.textContent = text; }
render = function () {
  const m = state.meta || {}; const chats = page === 'chats'; const conversation = !chats && activeView === 'conversation';
  renderGoal(chats ? null : m.goal);
  refreshSheetOnChoice();
  els.title.textContent = chats ? 'Chats' : (m.sessionTitle || 'Cortex');
  const status = m.error ? 'Unavailable' : m.undoing ? 'Undoing edit' : state.busy ? (m.status || 'Working') : (m.status || 'Ready');
  els.status.textContent = chats ? `${(m.sessions || []).length} conversations` : status;
  els.status.className = 'status ' + (m.error ? 'error' : state.busy || m.undoing ? 'busy' : '');
  els.header.classList.toggle('chats-page', chats); els.back.classList.toggle('hidden', chats);
  els.chats.classList.toggle('hidden', !chats); els.thread.classList.toggle('hidden', !conversation); els.composer.classList.toggle('hidden', !conversation);
  nav.classList.toggle('hidden', chats); runtimeStrip.classList.toggle('hidden', chats); eventView.classList.toggle('hidden', chats || activeView !== 'activity');
  for (const [tab, selected] of [[conversationTab, activeView === 'conversation'], [activityTab, activeView === 'activity']]) { tab.setAttribute('aria-selected', String(selected)); tab.tabIndex = selected ? 0 : -1; }
  activityTab.textContent = 'Activity' + (state.events?.length ? ` · ${state.events.length}` : '');
  const runtime = [m.provider && m.model ? `${m.provider} / ${m.model}` : m.model || 'Model not connected'];
  const used = (m.usage?.prompt || 0) + (m.usage?.completion || 0); if (used) runtime.push(`${used.toLocaleString()} tokens`);
  if (runtimeStrip.textContent !== runtime.join(' · ')) runtimeStrip.textContent = runtime.join(' · ');
  els.cwd.textContent = shortPath(m.cwd || 'Select workspace'); els.cwd.title = m.cwd || 'Select workspace'; els.model.textContent = m.model || 'Model';
  els.send.classList.toggle('hidden', state.busy); els.stop.classList.toggle('hidden', !state.busy); els.send.disabled = !els.prompt.value.trim() || state.busy || m.undoing;
  $('new').disabled = state.busy; els.prompt.setAttribute('aria-busy', String(state.busy));
  errorText.textContent = m.error || ''; errorBanner.classList.toggle('hidden', !m.error); retry.disabled = state.busy;
  renderChats(); renderThread(); if (!chats && activeView === 'activity') renderEvents();
  if (!els.backdrop.classList.contains('hidden')) renderSheet();
  jumpLatest.classList.toggle('hidden', !conversation || els.thread.scrollTop + els.thread.clientHeight >= els.thread.scrollHeight - 80);
  announce(status); persistView();
};
renderChats = function () {
  const query = chatSearch.value.trim().toLowerCase(); const sessions = (state.meta?.sessions || []).filter(s => !query || `${s.title || ''} ${s.cwd || ''}`.toLowerCase().includes(query));
  const fragment = document.createDocumentFragment(); let previousGroup = '';
  for (const session of sessions) {
    const group = dateGroup(session.started_at); if (group !== previousGroup) { const label = div('group-label'); label.textContent = group; fragment.append(label); previousGroup = group; }
    const row = button('', 'chat-row' + (session.current ? ' active' : '')); row.dataset.session = session.path; row.disabled = state.busy;
    const copy = document.createElement('span'); const title = div('chat-title'); title.textContent = session.title || 'Untitled chat';
    const subtitle = div('chat-sub'); subtitle.textContent = shortPath(session.cwd || session.path); copy.append(title, subtitle);
    const turns = div('chat-turn'); turns.textContent = session.turn ? String(session.turn) : ''; row.append(copy, turns); fragment.append(row);
  }
  if (!sessions.length) { const empty = div('empty-chats'); empty.textContent = query ? 'No conversations match your search.' : 'No conversations yet. Start a new chat to begin.'; fragment.append(empty); }
  chatList.replaceChildren(fragment);
};
function hero() {
  const root = div('hero'); const eyebrow = div('hero-eyebrow'); eyebrow.textContent = 'Cortex / Your workspace';
  const title = document.createElement('h1'); title.textContent = 'What can we build?'; const copy = document.createElement('p'); copy.textContent = 'Work through a change, investigate a problem, or explore your codebase. Every step stays visible.';
  root.append(eyebrow, title, copy);
  for (const [label, detail, prompt] of [
    ['Understand this project', 'Architecture, entry points, and conventions', 'Explain this project’s architecture and main entry points. Do not modify files.'],
    ['Review my changes', 'Bugs, edge cases, and missing tests', 'Review the current git diff for correctness issues and missing edge cases. Do not modify files.'],
    ['Plan a change', 'Inspect first, then build a clear plan', 'Help me plan a change. First inspect the codebase, then ask what I want to build.']]) {
    const b = button(label, 'suggestion'); const sub = document.createElement('span'); sub.textContent = detail; b.append(sub); b.onclick = () => { els.prompt.value = prompt; els.prompt.dispatchEvent(new Event('input')); els.prompt.focus(); }; root.append(b);
  }
  return root;
}
const messageNodes = new Map(); let emptyNode;
function paintThread() {
  if (page !== 'thread' || activeView !== 'conversation') return;
  const follow = forceScroll || els.thread.scrollTop + els.thread.clientHeight >= els.thread.scrollHeight - 80; const scroll = els.thread.scrollTop; forceScroll = false;
  const desired = []; const seen = new Set();
  const task = state.meta?.task;
  if (task) { const box = div('task'); const goal = div('task-goal'); goal.textContent = task.goal || 'Current task'; box.append(goal); for (const [i, step] of (task.steps || []).entries()) { const row = div('task-step'); row.textContent = (step.done ? '✓ ' : i === task.current_step ? '› ' : '') + (step.description || ''); box.append(row); } desired.push(box); }
  if (!state.messages?.length) { emptyNode ||= hero(); desired.push(emptyNode); }
  for (const [index, message] of (state.messages || []).entries()) {
    const id = message.id || `history-${index}`; seen.add(id); const signature = JSON.stringify(message); let entry = messageNodes.get(id);
    if (!entry || entry.signature !== signature) { entry = { signature, node: renderMessage(message) }; messageNodes.set(id, entry); }
    desired.push(entry.node);
  }
  for (const key of messageNodes.keys()) if (!seen.has(key)) messageNodes.delete(key);
  // Keep unchanged historical nodes in place during streaming, including selection and focus.
  desired.forEach((node, i) => { const current = els.thread.children[i]; if (node !== current) els.thread.insertBefore(node, current || null); });
  while (els.thread.children.length > desired.length) els.thread.lastElementChild.remove();
  if (follow) els.thread.scrollTop = els.thread.scrollHeight; else els.thread.scrollTop = scroll;
  jumpLatest.classList.toggle('hidden', follow);
}
renderThread = function (requestBottom = false) {
  forceScroll ||= requestBottom && state.messages?.at(-1)?.role === 'user';
  if (threadFrame) return; threadFrame = requestAnimationFrame(() => { threadFrame = 0; paintThread(); });
};
renderMessage = function (message) {
  const article = originalMessage(message); article.dataset.messageId = message.id || ''; article.setAttribute('aria-label', `${message.role === 'user' ? 'You' : 'Cortex'} message`);
  if (message.role !== 'user') {
    const label = div('message-label'); label.textContent = 'Cortex'; article.prepend(label);
    const reasoning = article.querySelector('.reasoning-body');
    if (reasoning) { reasoning.previousElementSibling?.remove(); const details = disclosure(`reasoning:${message.id}`, 'reasoning', false); const summary = document.createElement('summary'); summary.textContent = message.status === 'running' ? 'Thinking…' : 'Reasoning'; reasoning.replaceWith(details); details.append(summary, reasoning); }
  }
  for (const pre of article.querySelectorAll('.content pre')) {
    const code = pre.querySelector('code'); if (!code) continue; const copy = button('Copy code', 'code-copy'); copy.setAttribute('aria-label', 'Copy code block');
    copy.onclick = async () => { try { await copyText(code.textContent); copy.textContent = 'Copied'; } catch { copy.textContent = 'Copy failed'; } }; pre.prepend(copy);
  }
  return article;
};
function renderEvents() {
  if (eventFrame) return; eventFrame = requestAnimationFrame(() => {
    eventFrame = 0; const all = state.events || []; const rows = all.filter(e => (eventFilter === 'all' || groupOf(e) === eventFilter) && (!eventQuery || JSON.stringify(e).toLowerCase().includes(eventQuery)));
    const scroll = eventView.scrollTop; const fragment = document.createDocumentFragment();
    for (const event of rows) {
      const item = document.createElement('li'); const card = disclosure(`event:${event.id}`, 'event-card', false); card.dataset.error = String(/error|failed/.test(event.kind));
      const summary = document.createElement('summary'); const dot = div('event-dot'); dot.setAttribute('aria-hidden', 'true'); const text = document.createElement('span');
      const name = document.createElement('span'); name.className = 'event-name'; name.textContent = labels[event.kind] || String(event.kind || 'Unknown event').replaceAll('_', ' ');
      const desc = document.createElement('span'); desc.className = 'event-description'; desc.textContent = [event.tool?.Name, event.text || event.error, event.chunks > 1 ? `${event.chunks} chunks` : ''].filter(Boolean).join(' · ').slice(0,180); text.append(name, desc);
      const time = document.createElement('time'); time.className = 'event-time'; const date = new Date(event.time); time.textContent = Number.isNaN(date.getTime()) ? '' : date.toLocaleTimeString([], { hour:'2-digit', minute:'2-digit', second:'2-digit' });
      summary.append(dot, text, time); const payload = document.createElement('pre'); payload.tabIndex = 0; payload.setAttribute('aria-label', 'Event payload'); payload.textContent = formatJSON(event);
      const copy = button('Copy event', 'secondary event-copy'); copy.onclick = () => copyText(formatJSON(event)).then(() => announce('Event copied')).catch(() => announce('Could not copy event'));
      card.append(summary, payload, copy); item.append(card); fragment.append(item);
    }
    if (!rows.length) { const item = document.createElement('li'); item.className = 'empty-events'; item.textContent = all.length ? 'No events match these filters.' : 'Runtime activity appears here when you start a conversation.'; fragment.append(item); }
    const focusedKey = document.activeElement?.closest('[data-disclosure-key]')?.dataset.disclosureKey;
    eventList.replaceChildren(fragment); eventNote.textContent = state.journalError ? `Journal unavailable: ${state.journalError}` : `${rows.length} entries · streaming chunks grouped · full payloads in Open log`;
    if (focusedKey) [...eventList.querySelectorAll('[data-disclosure-key]')].find(x => x.dataset.disclosureKey === focusedKey)?.querySelector('summary')?.focus({ preventScroll:true });
    eventView.scrollTop = scroll;
  });
}
eventList.addEventListener('toggle', e => { const key = e.target?.dataset.disclosureKey; if (key) disclosureState.set(key, e.target.open); }, true);
window.addEventListener('message', ({ data }) => {
  if (data?.type === 'events') { state.events = data.events || []; state.journalError = data.journalError; activityTab.textContent = `Activity · ${state.events.length}`; if (activeView === 'activity') renderEvents(); }
  if (data?.type === 'sessionHistory') { activeView = 'conversation'; messageNodes.clear(); forceScroll = true; render(); }
});
renderSheet = function () {
  const current = document.activeElement; const controls = [...els.sheet.querySelectorAll('button,input,select')]; const index = controls.indexOf(current); const value = current?.value; const start = current?.selectionStart;
  originalSheet();
  for (const b of els.sheet.querySelectorAll('.sheet-tab,.segments button')) b.setAttribute('aria-pressed', String(b.classList.contains('active')));
  if (index >= 0) { const next = els.sheet.querySelectorAll('button,input,select')[index]; if (next) { next.focus({ preventScroll:true }); if (typeof value === 'string' && next.tagName === 'INPUT') { next.value = value; try { next.setSelectionRange(start, start); } catch {} } } }
};
openSheet = function (section) { returnFocus = document.activeElement; sheetSection = ['workspace','model'].includes(section) ? 'setup' : section; els.backdrop.classList.remove('hidden'); app.inert = true; renderSheet(); (els.sheet.querySelector('button') || els.sheet).focus(); };
closeSheet = function () { if (els.backdrop.classList.contains('hidden')) return; els.backdrop.classList.add('hidden'); app.inert = false; (returnFocus?.isConnected ? returnFocus : $('controls')).focus(); };
els.sheet.addEventListener('keydown', e => {
  if (e.key === 'Escape') { e.preventDefault(); closeSheet(); return; }
  if (e.key !== 'Tab') return;
  const controls = [...els.sheet.querySelectorAll('button:not(:disabled),input:not(:disabled),select:not(:disabled),a[href]')].filter(x => x.getClientRects().length); const first = controls[0], last = controls.at(-1);
  if (!first) { e.preventDefault(); els.sheet.focus(); } else if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); } else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
});
document.addEventListener('keydown', e => {
  if (e.altKey && ['1','2'].includes(e.key)) { e.preventDefault(); setView(e.key === '1' ? 'conversation' : 'activity', true); }
  if ((e.ctrlKey || e.metaKey) && e.key === 'Enter' && !e.isComposing && document.activeElement === els.prompt) { e.preventDefault(); send(); }
});
els.thread.addEventListener('scroll', () => jumpLatest.classList.toggle('hidden', page !== 'thread' || activeView !== 'conversation' || els.thread.scrollTop + els.thread.clientHeight >= els.thread.scrollHeight - 80));
$('new').onclick = () => { if (state.busy) return; activeView = 'conversation'; page = 'thread'; els.prompt.value = ''; forceScroll = true; post('newChat'); render(); els.prompt.focus(); };
autoGrow(); render();
