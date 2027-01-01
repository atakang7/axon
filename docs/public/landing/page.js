// The visitor's own system is picked already.
const pick = system => { document.querySelector(`.systems [value="${system}"]`).checked = true; };
const agent = navigator.userAgent;
pick(/Windows/.test(agent) ? 'windows' : /Mac|iPhone|iPad/.test(agent) ? 'apple' : 'linux');
for (const link of document.querySelectorAll('[data-pick]')) link.addEventListener('click', () => pick(link.dataset.pick));

const still = matchMedia('(prefers-reduced-motion: reduce)').matches;
if (!still) {
  document.documentElement.classList.add('js');
  requestAnimationFrame(() => requestAnimationFrame(() => document.querySelector('.wall').classList.add('in')));

  // --p runs from 0 to 1 while a section is held on screen.
  const tracks = [...document.querySelectorAll('.track')];
  const follow = () => {
    for (const track of tracks) {
      const { top, height } = track.getBoundingClientRect();
      const p = Math.min(1, Math.max(0, -top / (height - innerHeight)));
      track.style.setProperty('--p', p.toFixed(4));
    }
  };
  addEventListener('scroll', follow, { passive: true });
  addEventListener('resize', follow);
  follow();

  // Once the pieces have met, apps and agents take turns.
  const turns = [
    ['.any-agent', [['Claude Code', 'claude', 'agent'], ['Codex', 'openai', 'codex'], ['Axon Coder', 'mark', 'agent'], ['Your agent', 'plus', 'part']]],
    ['.any-app', [['Desktop', 'laptop', 'app'], ['Terminal', 'terminal', 'app'], ['VS Code', 'vscode', 'app'], ['Mobile', 'mobile', 'app'], ['Voice', 'voice', 'app']]],
  ];
  const meeting = document.querySelector('#acp');
  let turn = 0;
  setInterval(() => {
    if (Number(meeting.style.getPropertyValue('--p')) < 0.55) return;
    const [which, options] = turns[turn++ % turns.length];
    const pieces = document.querySelectorAll(which);
    pieces.forEach(piece => piece.classList.add('out'));
    setTimeout(() => {
      options.push(options.shift());
      const [name, icon, family] = options[0];
      for (const piece of pieces) {
        piece.querySelector('text').textContent = name;
        piece.querySelector('use').setAttribute('href', `#i-${icon}`);
        piece.setAttribute('class', `pc ${family} swap ${which.slice(1)}`);
      }
    }, 420);
  }, 1500);
}

const feedback = document.querySelector('#feedback');
let timer;
for (const button of document.querySelectorAll('[data-copy]')) {
  button.addEventListener('click', async () => {
    const id = button.dataset.copy;
    const value = id === 'site' ? document.querySelector('[rel="canonical"]').href : document.getElementById(id).textContent;
    try {
      await navigator.clipboard.writeText(value);
      feedback.textContent = id === 'site' ? 'Link copied' : 'Copied';
      const label = button.querySelector('span');
      if (label) {
        label.textContent = 'Copied. Now paste it.';
        setTimeout(() => { label.textContent = 'Copy'; }, 2500);
      }
    } catch {
      window.prompt('Copy this text', value);
      return;
    }
    clearTimeout(timer);
    timer = setTimeout(() => { feedback.textContent = ''; }, 2000);
  });
}
