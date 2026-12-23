// The page works without this. It opens the list of contents where there is
// room for it, and adds a button that copies an example.
const wide = matchMedia('(min-width: 64rem)');
const contents = document.getElementById('contents');
const fit = () => { contents.open = wide.matches; };
wide.addEventListener('change', fit);
fit();
contents.addEventListener('click', (e) => {
  if (e.target.closest('a') && !wide.matches) contents.open = false;
});

if (navigator.clipboard) {
  for (const box of document.querySelectorAll('.file')) {
    const b = document.createElement('button');
    b.type = 'button';
    b.textContent = 'Copy';
    b.addEventListener('click', async () => {
      try {
        await navigator.clipboard.writeText(box.querySelector('pre').textContent);
        b.textContent = 'Copied';
      } catch {
        b.textContent = 'Couldn’t copy';
        b.classList.add('error');
      }
      setTimeout(() => { b.textContent = 'Copy'; b.classList.remove('error'); }, 2000);
    });
    box.append(b);
  }
}
