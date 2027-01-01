const get = document.querySelector('#get');
const platform = navigator.userAgent;
const mobile = /Android|iPhone|iPad|Mobile/.test(platform) ||
  (/Macintosh/.test(platform) && navigator.maxTouchPoints > 1);

// Only Windows has one binary. Let Mac and Linux visitors choose their CPU.
const compact = matchMedia('(max-width: 480px)');
function labelDownload() {
  let title = 'Download Axon';
  if (!mobile && !compact.matches) {
    if (/Windows/.test(platform)) title = 'Download for Windows';
    if (/Macintosh/.test(platform)) title = 'Get Axon for Mac';
    if (/Linux/.test(platform)) title = 'Get Axon for Linux';
  }
  get.querySelector('span').textContent = title;
}
if (!mobile && /Windows/.test(platform)) {
  get.href = document.querySelector('.build[href$=".exe"]').href;
}
labelDownload();
compact.addEventListener('change', labelDownload);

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
  once: ['All tests passed.', 'Coder ran go test ./... on dev-server. The next run still needs your approval.'],
  always: ['All tests passed. Rule saved.', 'Coder can run this command on dev-server again without asking you.'],
  deny: ['Command declined.', 'The edit is still on dev-server. The tests never ran, so the fix is unverified.'],
};
const client = document.querySelector('.client');
const request = client.querySelector('.request');
const outcome = client.querySelector('.outcome');
const statusLabel = client.querySelector('#status');
const reset = client.querySelector('#reset');
let lastDecision;
for (const button of request.querySelectorAll('[data-decision]')) {
  button.addEventListener('click', () => {
    lastDecision = button;
    const choice = button.dataset.decision;
    const [title, message] = decisions[choice];
    client.classList.add(choice === 'deny' ? 'denied' : 'done');
    statusLabel.textContent = choice === 'deny' ? 'Declined' : 'Complete';
    outcome.querySelector('strong').textContent = title;
    outcome.querySelector('p').textContent = message;
    request.hidden = true;
    outcome.hidden = false;
    reset.focus({ preventScroll: true });
  });
}
reset.addEventListener('click', () => {
  outcome.hidden = true;
  request.hidden = false;
  client.classList.remove('done', 'denied');
  statusLabel.textContent = 'Needs you';
  lastDecision.focus({ preventScroll: true });
});

const roles = document.querySelectorAll('.roles button');
const copyAgent = document.querySelector('.editor [data-copy]');
for (const button of roles) {
  button.addEventListener('click', () => {
    for (const tab of roles) {
      tab.setAttribute('aria-pressed', String(tab === button));
      document.getElementById(tab.getAttribute('aria-controls')).hidden = tab !== button;
    }
    copyAgent.dataset.copy = button.getAttribute('aria-controls');
  });
}

const feedback = document.querySelector('#feedback');
let timer;
for (const button of document.querySelectorAll('[data-copy]')) {
  button.addEventListener('click', async () => {
    const id = button.dataset.copy;
    const value = id === 'site' ? document.querySelector('[rel="canonical"]').href : document.getElementById(id).textContent;
    try {
      await navigator.clipboard.writeText(value);
      feedback.textContent = id === 'site' ? 'Link copied' : 'Copied to clipboard';
    } catch {
      window.prompt('Copy this text', value);
      return;
    }
    clearTimeout(timer);
    timer = setTimeout(() => { feedback.textContent = ''; }, 2000);
  });
}

// Trace the three lobes in the artwork with brief pulses. The image is
// complete without canvas, including in reduced-motion and print views.
const canvas = document.querySelector('.art canvas');
const context = canvas.getContext('2d');
const reduced = matchMedia('(prefers-reduced-motion: reduce)');
if (context && !reduced.matches) {
  const tau = 2 * Math.PI;
  const { sin, cos } = Math;
  const rotate = (x, y, a) => [x * cos(a) - y * sin(a), x * sin(a) + y * cos(a)];
  const points = Array.from({ length: 720 }, (_, index) => {
    const t = index * tau / 720;
    let x = .99 * cos(2 * t) + .5 * cos(t);
    let y = .99 * sin(2 * t) - .5 * sin(t);
    let z = .88 * sin(3 * t);
    [x, z] = rotate(x, z, .06);
    [y, z] = rotate(y, z, .24);
    [x, y] = rotate(x, y, -1.41);
    const scale = 1 / (1 - .075 * z);
    return [400 + x * 175 * scale, 350 + y * 155 * scale];
  });
  context.scale(canvas.width / 800, canvas.width / 800);
  context.globalCompositeOperation = 'lighter';
  context.fillStyle = '#daebff';
  const halo = context.createRadialGradient(0, 0, 0, 0, 0, 26);
  halo.addColorStop(0, '#bcdeff');
  halo.addColorStop(.2, '#5e98ff8c');
  halo.addColorStop(1, '#305cff00');
  let start;
  let frame;
  function trace(now) {
    context.clearRect(0, 0, 800, 700);
    const progress = (now - start) / 4600;
    if (progress >= 1 || reduced.matches || document.hidden) {
      frame = null;
      return;
    }
    const opacity = Math.min(1, progress * 8, (1 - progress) * 6);
    for (let i = 0; i < 3; i++) {
      const lead = progress + i / 3;
      for (let tail = 0; tail < 45; tail++) {
        const offset = (lead - tail / 1450 + 1) % 1 * points.length;
        const a = points[Math.floor(offset)];
        const b = points[(Math.floor(offset) + 1) % points.length];
        const f = offset % 1;
        context.save();
        context.translate(a[0] * (1 - f) + b[0] * f, a[1] * (1 - f) + b[1] * f);
        context.globalAlpha = Math.max(0, opacity) * (1 - tail / 45) ** 2;
        if (!tail) {
          context.fillStyle = halo;
          context.fillRect(-26, -26, 52, 52);
          context.fillStyle = '#fff';
        }
        context.beginPath();
        context.arc(0, 0, tail ? .96 : 2.8, 0, tau);
        context.fill();
        context.restore();
      }
    }
    frame = requestAnimationFrame(trace);
  }
  function play() {
    if (frame || reduced.matches) return;
    start = performance.now();
    frame = requestAnimationFrame(trace);
  }
  play();
  document.querySelector('.hero').addEventListener('pointerenter', play);
}
