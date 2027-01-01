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
