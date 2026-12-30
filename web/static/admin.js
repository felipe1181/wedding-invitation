// Progressive enhancement for the couple's panel: every form also works without this script.
(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);

  // ---------- login ----------
  const login = $('login-form');
  if (login) {
    const reveal = $('reveal'), password = $('password'), submit = login.querySelector('.primary');
    reveal.hidden = false;
    reveal.addEventListener('click', () => {
      const show = password.type === 'password';
      password.type = show ? 'text' : 'password';
      reveal.textContent = show ? 'Ocultar' : 'Mostrar';
      reveal.setAttribute('aria-pressed', String(show));
    });
    Turnstile.mount(login);
    login.addEventListener('submit', (e) => {
      e.preventDefault();
      if (submit.getAttribute('aria-busy') === 'true') return;
      submit.setAttribute('aria-busy', 'true');
      password.type = 'password';
      // If Turnstile never answers, submit anyway: the server explains the problem.
      Turnstile.ready(login).catch(() => {}).then(() => login.submit());
    });
    return;
  }

  // ---------- panel: submit in the background and replace only the live parts ----------
  let queue = Promise.resolve();

  async function send(form, body) {
    const res = await fetch(form.action, { method: 'POST', body, credentials: 'same-origin' });
    if (!res.ok || new URL(res.url).pathname === '/admin/login') { location.href = res.ok ? res.url : location.href; return; }
    const next = new DOMParser().parseFromString(await res.text(), 'text/html');
    const active = document.activeElement, focused = active && active.id;
    // Whatever is being typed in other forms must survive the refresh.
    const typed = [...document.querySelectorAll('input[id]:not([type="file"]),textarea[id]')]
      .filter((el) => el.form && el.form.action !== form.action && el.value !== el.defaultValue);
    const open = [...document.querySelectorAll('details[open]')].map((d) => d.id);
    const keep = form.hasAttribute('data-keep') && form.closest('[data-live]'); // so a playing preview goes on
    if (keep) {
      for (const el of form.elements) { el.defaultValue = el.value; el.defaultChecked = el.checked; }
      const status = form.querySelector('[role="status"]');
      status.textContent = 'Alterações salvas.';
      setTimeout(() => { status.textContent = ''; }, 2500);
    }
    for (const old of document.querySelectorAll('[data-live]')) {
      if (old === keep) continue;
      const fresh = next.getElementById(old.id);
      if (fresh && !fresh.isEqualNode(old)) old.replaceWith(fresh);
    }
    for (const id of open) if ($(id)) $(id).open = true;
    musicTools();
    for (const el of typed) if ($(el.id)) $(el.id).value = el.value;
    if (focused && document.activeElement === document.body && $(focused)) {
      $(focused).focus({ preventScroll: true });
      try { $(focused).setSelectionRange(active.selectionStart, active.selectionEnd); } catch (e) { /* not a text field */ }
    }
    if (location.pathname === '/admin') { // keep the filter on reload, but not the undo bar
      const url = new URL(res.url);
      url.searchParams.delete('undo'); url.searchParams.delete('full');
      history.replaceState(null, '', url);
    }
    if (form.id === 'settings-form') $('saved').textContent = 'Alterações salvas.';
  }

  // Shrinks a photo in the browser, which also applies its rotation and leaves its hidden data behind.
  // It goes as JPEG because Safari cannot create WebP; the server converts it.
  async function shrink(file, side) {
    const url = URL.createObjectURL(file), img = new Image();
    try {
      await new Promise((ok, fail) => { img.onload = ok; img.onerror = fail; img.src = url; });
      const scale = Math.min(1, side / Math.max(img.naturalWidth, img.naturalHeight));
      const width = Math.max(1, Math.round(img.naturalWidth * scale)), height = Math.max(1, Math.round(img.naturalHeight * scale));
      let from = img;
      for (const step of scale < .5 ? [2, 1] : [1]) { // two steps keep the details of big photos
        const canvas = document.createElement('canvas');
        canvas.width = width * step; canvas.height = height * step;
        const ctx = canvas.getContext('2d');
        ctx.fillStyle = '#fff'; ctx.fillRect(0, 0, canvas.width, canvas.height);
        ctx.imageSmoothingQuality = 'high';
        ctx.drawImage(from, 0, 0, canvas.width, canvas.height);
        from = canvas;
      }
      return await new Promise((ok, fail) => from.toBlob((blob) => blob ? ok(blob) : fail(new Error('empty')), 'image/jpeg', .92));
    } finally { URL.revokeObjectURL(url); }
  }

  async function sendPhoto(form, file, side, status) {
    const body = new FormData();
    try { body.append('photo', await shrink(file, side), 'photo.jpg'); } catch (e) {
      status.textContent = 'Este navegador não abre essa foto. Escolha outra, em JPG ou PNG.';
      form.reset();
      return;
    }
    await send(form, body);
  }

  // ---------- where the music starts ----------
  function musicTools() { // runs again whenever the music box is replaced
    for (const id of ['music-try', 'music-here']) if ($(id)) $(id).hidden = false;
  }
  function checkMusicStart() {
    const minutes = $('music-minutes'), seconds = $('music-seconds'), track = $('track');
    const start = Number(minutes.value) * 60 + Number(seconds.value), total = Math.floor(track.duration || 0);
    seconds.setCustomValidity(total && start >= total ? 'A música tem só ' + Math.floor(total / 60) + ' min e ' + total % 60 + ' s.' : '');
    return start;
  }
  document.addEventListener('click', (e) => {
    if (e.target.id === 'music-try') {
      const start = checkMusicStart(), track = $('track');
      if (!e.target.form.reportValidity()) return;
      track.currentTime = start;
      track.play().catch(() => {});
    } else if (e.target.id === 'music-here') {
      const now = Math.min(3599, Math.floor($('track').currentTime));
      $('music-minutes').value = Math.floor(now / 60); $('music-seconds').value = now % 60;
      checkMusicStart();
      submitInBackground(e.target.form);
    }
  });
  musicTools();

  function submitInBackground(form) {
    const upload = form.enctype === 'multipart/form-data', data = new FormData(form);
    const body = upload ? data : new URLSearchParams(data);
    const status = form.querySelector('[role="status"]');
    if (upload) {
      const input = form.querySelector('[type="file"]');
      if (input.files[0].size > (input.dataset.max || Infinity)) {
        const alert = form.parentElement.querySelector('.alert');
        if (alert) alert.remove();
        status.textContent = 'Esse arquivo passa de 20 MB. Escolha um menor.';
        form.reset();
        return;
      }
      status.textContent = input.dataset.side ? 'Preparando a foto…' : 'Enviando a música…';
    }
    const photo = upload && form.querySelector('[data-side]'), file = photo && photo.files[0];
    queue = queue.then(() => photo ? sendPhoto(form, file, Number(photo.dataset.side), status) : send(form, body)).catch(() => {
      if (upload) form.reset();
      const saved = status || $('saved');
      if (saved) saved.textContent = 'Não conseguimos salvar. Confira a internet e tente de novo.';
      else location.reload();
    });
  }

  document.addEventListener('submit', (e) => {
    if (!e.target.matches('[data-swap]')) return;
    e.preventDefault();
    submitInBackground(e.target);
    const details = e.target.closest('details');
    if (details) details.open = false; // the closed line shows the saved message
  });
  document.addEventListener('input', (e) => {
    if (e.target.id === 'photo-focus') for (const img of document.querySelectorAll('.photo-preview')) img.style.objectPosition = e.target.value + '% ' + e.target.value + '%';
  });
  document.addEventListener('change', (e) => {
    const form = e.target.form; // also finds fields placed outside their form
    if (!form || !form.matches('[data-auto]')) return;
    if (form.matches('.music-options')) { checkMusicStart(); if (!form.reportValidity()) return; }
    if (form.checkValidity()) submitInBackground(form);
    else if (form.matches('.rename')) form.reset(); // an empty name goes back to the old one
  });

  // ---------- copying ----------
  async function copy(text) {
    try { await navigator.clipboard.writeText(text); return true; } catch (e) { return false; }
  }
  document.addEventListener('click', async (e) => {
    const link = e.target.closest('[data-copy]');
    if (!link) return;
    e.preventDefault();
    if (await copy(link.dataset.copy)) {
      const label = link.dataset.label = link.dataset.label || link.textContent;
      link.textContent = 'Link copiado';
      setTimeout(() => { link.textContent = label; }, 2500);
    } else window.prompt('Copie o link deste convite:', link.dataset.copy);
  });
  const buffet = $('copy-buffet');
  if (buffet) {
    const manual = $('buffet-manual');
    buffet.hidden = false; manual.hidden = true;
    buffet.addEventListener('click', async () => {
      if (await copy($('buffet-text').value)) buffet.textContent = 'Lista copiada';
      else { manual.hidden = false; $('buffet-text').select(); }
    });
  }
})();
