// Small wrapper around Cloudflare Turnstile. Everything is a no-op when no site key is configured.
const Turnstile = (() => {
  'use strict';
  const widgets = new WeakMap();
  const slot = (scope) => scope.querySelector('.turnstile');
  const key = (el) => el.closest('[data-turnstile-key]').dataset.turnstileKey;
  const wait = (test, ms) => new Promise((ok, fail) => {
    const end = Date.now() + ms;
    (function check() { if (test()) ok(); else if (Date.now() > end) fail(new Error('turnstile timeout')); else setTimeout(check, 100); })();
  });

  function mount(scope) {
    const el = slot(scope);
    if (!el || !key(el) || widgets.has(el)) return;
    wait(() => window.turnstile, 15000).then(() => {
      if (widgets.has(el) || !el.isConnected) return;
      widgets.set(el, window.turnstile.render(el, { sitekey: key(el), action: el.dataset.action, appearance: 'interaction-only', language: 'pt-br' }));
    }, () => {});
  }
  // Resolves once the form carries a token. The long limit leaves time for a visible challenge.
  function ready(form) {
    const el = slot(form);
    if (!el || !key(el)) return Promise.resolve();
    mount(form);
    return wait(() => { const i = el.querySelector('[name="cf-turnstile-response"]'); return i && i.value; }, 60000);
  }
  function reset(form) {
    const el = slot(form);
    if (el && widgets.has(el)) window.turnstile.reset(widgets.get(el));
  }
  return { mount, ready, reset };
})();
