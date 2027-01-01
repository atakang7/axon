// On Windows, the Download button fetches the one Windows binary directly.
// Mac and Linux visitors pick their CPU from the list under it.
const download = document.querySelector('#download');
const platform = navigator.userAgent;
const mobile = /Android|iPhone|iPad|Mobile/.test(platform) ||
  (/Macintosh/.test(platform) && navigator.maxTouchPoints > 1);
if (!mobile && /Windows/.test(platform)) {
  download.href = document.querySelector('.builds a[href$=".exe"]').href;
  download.textContent = 'Download for Windows';
}

const menu = document.querySelector('#menu');
const nav = document.querySelector('#nav');
function toggleMenu(open) {
  menu.setAttribute('aria-expanded', String(open));
  nav.classList.toggle('open', open);
  if (open) nav.querySelector('a').focus();
}
menu.addEventListener('click', () => toggleMenu(!nav.classList.contains('open')));
document.addEventListener('click', event => {
  if (nav.classList.contains('open') && !menu.contains(event.target)) toggleMenu(false);
});
document.addEventListener('keydown', event => {
  if (event.key === 'Escape' && nav.classList.contains('open')) {
    toggleMenu(false);
    menu.focus();
  }
});

// A local simulation. No agent, permission or shell is connected to this page.
const decisions = {
  once: ['All tests passed.', 'coder ran go test ./... on dev-server. The next run still needs your approval.', 'green', 'Done'],
  always: ['All tests passed. Rule saved.', 'coder can run this command on dev-server again without asking you.', 'green', 'Done'],
  deny: ['Command declined.', 'The edit is still on dev-server. The tests never ran, so the fix is unverified.', 'red', 'Declined'],
};
const demo = document.querySelector('.demo');
const request = demo.querySelector('.request');
const outcome = demo.querySelector('.outcome');
const statusLabel = demo.querySelector('#status');
const dot = demo.querySelector('#dot');
const reset = demo.querySelector('#reset');
let lastDecision;
for (const button of request.querySelectorAll('[data-decision]')) {
  button.addEventListener('click', () => {
    lastDecision = button;
    const [title, message, color, state] = decisions[button.dataset.decision];
    dot.className = `dot ${color}`;
    statusLabel.textContent = state;
    outcome.querySelector('strong').textContent = title;
    outcome.querySelector('.detail').textContent = message;
    request.hidden = true;
    outcome.hidden = false;
    reset.focus({ preventScroll: true });
  });
}
reset.addEventListener('click', () => {
  outcome.hidden = true;
  request.hidden = false;
  dot.className = 'dot amber';
  statusLabel.textContent = 'Needs you';
  lastDecision.focus({ preventScroll: true });
});

const feedback = document.querySelector('#feedback');
let timer;
for (const button of document.querySelectorAll('[data-copy]')) {
  button.addEventListener('click', async () => {
    const id = button.dataset.copy;
    let value = id === 'site' ? document.querySelector('[rel="canonical"]').href : document.getElementById(id).textContent;
    // Copy only the commands, not the prompt signs and comments.
    if (id === 'join') value = value.split('\n').map(line => line.replace(/^\$ /, '').replace(/\s+#.*$/, '')).join('\n');
    try {
      await navigator.clipboard.writeText(value);
      feedback.textContent = id === 'site' ? 'Link copied' : 'Copied';
    } catch {
      window.prompt('Copy this text', value);
      return;
    }
    clearTimeout(timer);
    timer = setTimeout(() => { feedback.textContent = ''; }, 2000);
  });
}
