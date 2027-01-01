// The visitor's own system comes first.
const system = /Windows/.test(navigator.userAgent) ? 'windows' : 'unix';
document.querySelector(`[data-system="${system}"]`).classList.add('here');

// Pictures put themselves together when you reach them.
document.documentElement.classList.add('js');
const seen = new IntersectionObserver(entries => {
  for (const entry of entries) {
    if (!entry.isIntersecting) continue;
    entry.target.classList.add('in');
    seen.unobserve(entry.target);
  }
}, { threshold: 0.35 });
document.querySelectorAll('.puzzle, .board').forEach(picture => seen.observe(picture));

// Any app and any agent snap onto ACP, one after the other.
const turns = [
  ['#any-agent', ['Claude Code', 'Codex', 'Axon Coder', 'Your agent']],
  ['#any-app', ['Desktop', 'Terminal', 'VS Code', 'Mobile', 'Voice']],
];
if (!matchMedia('(prefers-reduced-motion: reduce)').matches) {
  let turn = 0;
  setInterval(() => {
    const [id, names] = turns[turn++ % turns.length];
    const piece = document.querySelector(id);
    piece.classList.add('out');
    setTimeout(() => {
      names.push(names.shift());
      piece.querySelector('text').textContent = names[0];
      piece.classList.remove('out');
    }, 450);
  }, 1600);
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

const feedback = document.querySelector('#feedback');
let timer;
for (const button of document.querySelectorAll('[data-copy]')) {
  button.addEventListener('click', async () => {
    const id = button.dataset.copy;
    const value = id === 'site' ? document.querySelector('[rel="canonical"]').href : document.getElementById(id).textContent;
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
