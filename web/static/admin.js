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
    // Something being typed in another form must survive the refresh.
    const typing = active && active.form && active.form.action !== form.action && 'defaultValue' in active && active.value !== active.defaultValue ? active : null;
    const open = [...document.querySelectorAll('details[open]')].map((d) => d.id);
    for (const old of document.querySelectorAll('[data-live]')) {
      const fresh = next.getElementById(old.id);
      if (fresh && !fresh.isEqualNode(old)) old.replaceWith(fresh);
    }
    for (const id of open) if ($(id)) $(id).open = true;
    if (focused && document.activeElement === document.body && $(focused)) {
      $(focused).focus({ preventScroll: true });
      if (typing) {
        $(focused).value = typing.value;
        try { $(focused).setSelectionRange(typing.selectionStart, typing.selectionEnd); } catch (e) { /* not a text field */ }
      }
    }
    if (location.pathname === '/admin') { // keep the filter on reload, but not the undo bar
      const url = new URL(res.url);
      url.searchParams.delete('undo'); url.searchParams.delete('full');
      history.replaceState(null, '', url);
    }
    if (form.id === 'settings-form') $('saved').textContent = 'Alterações salvas.';
  }

  function submitInBackground(form) {
    const upload = form.enctype === 'multipart/form-data', data = new FormData(form);
    const body = upload ? data : new URLSearchParams(data);
    const status = form.querySelector('[role="status"]');
    if (upload) {
      const input = form.querySelector('[type="file"]');
      if (input.files[0].size > input.dataset.max) {
        const alert = form.parentElement.querySelector('.alert');
        if (alert) alert.remove();
        status.textContent = 'Esse arquivo passa de 20 MB. Escolha um menor.';
        form.reset();
        return;
      }
      status.textContent = 'Enviando a música…';
    }
    queue = queue.then(() => send(form, body)).catch(() => {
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
  document.addEventListener('change', (e) => {
    const form = e.target.form; // also finds fields placed outside their form
    if (!form || !form.matches('[data-auto]')) return;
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
