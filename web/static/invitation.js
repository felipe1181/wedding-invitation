// Letter opening scene and RSVP form behaviour.
// The drawing code is a direct port of the approved design; keep its numbers untouched.
(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);
  const root = $('root'), scroller = $('scroller'), letter = $('letter'), still = $('still'), canvas = $('scene');
  const openButton = $('open'), hint = $('hint'), hintText = $('hint-text'), skip = $('skip');
  const ctx = canvas.getContext('2d');

  // ---------- scene geometry, drawn for three formats: mobile, tablet and desktop ----------
  const FORMATS = {
    m: { W: 390, H: 844, T0: 400, tip: 404, hw: 35, yb: 440, yc: 838, sy: 392, sd: 138, r: 104, hintY: 520 },
    t: { W: 820, H: 1140, T0: 540, tip: 545, hw: 72, yb: 594, yc: 1132, sy: 530, sd: 230, r: 165, hintY: 700 },
    d: { W: 1440, H: 900, T0: 436, tip: 441, hw: 60, yb: 490, yc: 894, sy: 428, sd: 210, r: 118, hintY: 584 }
  };

  let phase = 'closed', cover = null, geometry = null, images = null, petals = [];
  let requested = '', sceneReady = false, ready = Promise.reject(), start = null, raf = 0;
  let beam = null, veil = null, veilScale = 1, opening = false, skipTimer = 0, endTimer = 0;
  ready.catch(() => {});

  const px = (n) => n.toFixed(1) + 'px';
  const makeCanvas = (w, h) => { const c = document.createElement('canvas'); c.width = w; c.height = h; return c; };

  function setPhase(next) {
    phase = next;
    root.dataset.phase = next;
    letter.hidden = next === 'open';
    openButton.hidden = next !== 'closed';
    if (next !== 'opening') skip.hidden = true;
  }

  // Google Maps is heavy, so at most the maps near the screen exist at a time. On Android the system may
  // kill a map to free memory, and Chrome then shows a broken frame that this page cannot detect. There a
  // map only loads when tapped, and every map is removed while the page is in the background.
  const android = /Android/i.test(navigator.userAgent), near = new Set();

  function addMap(box) {
    if (box.querySelector('iframe') || document.hidden) return;
    const frame = document.createElement('iframe');
    frame.title = 'Mapa do local'; frame.referrerPolicy = 'no-referrer'; frame.allowFullscreen = true;
    box.classList.add('loading');
    // Google draws the map shortly after the frame loads; the pin stays until then.
    frame.addEventListener('load', () => setTimeout(() => { if (frame.isConnected) box.classList.add('loaded'); }, 700), { once: true });
    frame.src = box.dataset.map;
    box.append(frame);
    box.querySelector('.map-open').hidden = true;
  }

  function removeMap(box) {
    const frame = box.querySelector('iframe');
    if (frame) frame.remove();
    box.classList.remove('loading', 'loaded');
    box.querySelector('.map-open').hidden = !android;
  }

  const boxes = [...root.querySelectorAll('.map-frame')];
  for (const box of boxes) {
    removeMap(box);
    box.querySelector('.map-open').addEventListener('click', () => addMap(box));
  }

  // The maps start loading when the page is ready, still behind the sealed letter.
  function watchMaps() {
    const observer = new IntersectionObserver((entries) => {
      for (const { target, isIntersecting } of entries) {
        if (isIntersecting) { near.add(target); if (!android) addMap(target); } else { near.delete(target); removeMap(target); }
      }
    }, { root: scroller, rootMargin: '150% 0px' });
    boxes.forEach((box) => observer.observe(box));
    if (matchMedia('(pointer: coarse)').matches) {
      document.addEventListener('visibilitychange', () => {
        if (document.hidden) boxes.forEach(removeMap);
        else if (!android) near.forEach(addMap);
      });
    }
  }

  // Lifts the loading screen once the fonts and the first images are ready, or after 6 seconds at most.
  function revealPage() {
    const settled = (img) => img.complete ? null : new Promise((ok) => { img.onload = img.onerror = ok; });
    const wanted = [$('still-envelope'), $('still-seal'), ...root.querySelectorAll('.s1 img')].map(settled);
    const fonts = document.fonts ? document.fonts.ready : null;
    Promise.race([
      Promise.allSettled([...wanted, fonts, ready, image('paper.jpg')]),
      new Promise((ok) => setTimeout(ok, 6000)),
    ]).then(() => { measure(); $('loader').classList.add('done'); watchMaps(); if (music) music.preload = 'auto'; });
  }

  // Measures the real space and picks mobile, portrait tablet or landscape.
  function measure() {
    const vw = root.clientWidth, vh = root.clientHeight;
    if (!vw || !vh) return;
    const mode = vw >= 700 && vw / vh > 1.05 ? 'd' : vw >= 600 ? 't' : 'm';
    const z = mode === 'd' ? Math.max(.85, Math.min(2.4, vw / 1120, vh / 640)) : mode === 't' ? Math.min(vw / 540, vh / 860) : Math.min(1.4, vw / 390);
    root.style.setProperty('--z', z.toFixed(4));
    root.style.setProperty('--alt', (vh / z).toFixed(2) + 'px');
    root.dataset.mode = mode;
    fitNames(mode, vh / z);
    const G = FORMATS[mode], c = Math.max(vw / G.W, vh / G.H);
    cover = { c, x: (vw - G.W * c) / 2, y: (vh - G.H * c) / 2, vw, vh };
    const d = Math.min(window.devicePixelRatio || 1, 2, Math.sqrt(3.4e6 / (vw * vh))), w = Math.round(vw * d), h = Math.round(vh * d);
    if (canvas.width !== w || canvas.height !== h) { canvas.width = w; canvas.height = h; }
    cover.d = w / vw;
    placeStill(mode, G, c);
    if (phase !== 'open') load(mode);
  }

  // Makes the whole first section fit in the first view, with the names as large as possible up to
  // the design's size. The names come from the panel, so they can be long enough to wrap.
  function fitNames(mode, view) {
    const section = root.querySelector('.s1'), names = section.querySelector('.names');
    const lines = [names.querySelector('.name1'), names.querySelector('.name2')];
    const largest = mode === 'd' ? 96 : 80, wrapped = mode === 'd' ? 70 : 80;
    const fits = (size, maxRows) => section.offsetHeight <= view + 1 && lines.every((l) => {
      const rows = Math.round(l.offsetHeight / (size * 1.02));
      return l.scrollWidth <= l.clientWidth + 1 && rows <= maxRows && (rows === 1 || size <= wrapped);
    });
    const setSize = (size) => root.style.setProperty('--names', size + 'px');
    const search = () => {
      // Two rows per name read better than three, unless the letters would get too small.
      for (const [maxRows, floor] of [[2, 44], [9, 30]]) {
        for (let size = largest; size >= floor; size -= 2) {
          setSize(size);
          if (fits(size, maxRows)) return size;
        }
      }
      return 0;
    };
    // Level 1 tightens the spacing and level 2 also drops the emblem. Use the first level that is good enough.
    const sizes = [0, 1, 2].map((level) => { root.dataset.compact = level; return search(); });
    const level = sizes.findIndex((size) => size >= Math.max(...sizes) * .9);
    root.dataset.compact = sizes[level] ? level : 2;
    setSize(sizes[level] || 30);
  }

  // Static envelope shown while the canvas images are loading.
  function placeStill(mode, G, c) {
    const cx = G.W / 2, qb = 17 * G.sd / 138, dy = qb * (G.tip + 14) / (cx + 6);
    still.style.left = px(cover.x); still.style.top = px(cover.y); still.style.width = px(G.W * c); still.style.height = px(G.H * c);
    const envelope = $('still-envelope'), src = '/static/img/envelope-' + mode + '.jpg';
    if (envelope.getAttribute('src') !== src) envelope.src = src;
    $('still-svg').setAttribute('viewBox', '0 0 ' + G.W + ' ' + G.H);
    $('still-flap').setAttribute('d', 'M-6 -14L' + (cx - qb) + ' ' + (G.tip - dy) + 'Q' + cx + ' ' + (G.tip + 7) + ' ' + (cx + qb) + ' ' + (G.tip - dy) + 'L' + (G.W + 6) + ' -14Z');
    $('still-pocket').setAttribute('d', 'M0 ' + G.yc + 'L' + (cx - G.hw) + ' ' + G.yb + 'H' + (cx + G.hw) + 'L' + G.W + ' ' + G.yc);
    const seal = $('still-seal');
    seal.style.left = px((cx - G.sd / 2) * c); seal.style.top = px((G.sy - G.sd / 2) * c); seal.style.width = px(G.sd * c);
    hint.style.top = px(cover.y + G.hintY * c);
    hintText.textContent = mode === 'd' && !matchMedia('(pointer: coarse)').matches ? 'Clique no selo para abrir' : 'Toque para abrir';
  }

  const cache = {};
  const image = (name) => cache[name] = cache[name] || new Promise((ok, fail) => {
    const i = new Image();
    i.onload = () => (i.decode ? i.decode().then(() => ok(i), () => ok(i)) : ok(i));
    i.onerror = () => { delete cache[name]; fail(new Error(name)); };
    i.src = '/static/img/' + name;
  });

  function load(mode) {
    if (requested !== mode) {
      requested = mode; sceneReady = false;
      ready = Promise.all(['envelope-' + mode + '.jpg', 'copper-' + mode + '.webp', 'glow-' + mode + '.webp', 'flap.jpg', 'gold-lining.jpg', 'petals.webp', 'seal.webp'].map(image)).then((f) => {
        if (requested !== mode) return;
        images = { envelope: f[0], copper: f[1], glow: f[2], flap: f[3], lining: f[4], petals: f[5], seal: f[6] };
        geometry = FORMATS[mode]; prepare(mode); sceneReady = true;
      });
    }
    ready.then(() => { cancelAnimationFrame(raf); loop(); }, () => { requested = ''; });
  }

  function prepare(mode) {
    const G = geometry;
    veilScale = images.glow.naturalWidth / G.W;
    veil = makeCanvas(images.glow.naturalWidth, images.glow.naturalHeight);
    if (!beam) { // soft light beam, painted only once
      const f = makeCanvas(64, 256), x = f.getContext('2d'), d = x.createImageData(64, 256);
      for (let j = 0; j < 256; j++) for (let i = 0; i < 64; i++) { const width = 3 + 24 * j / 256, a = Math.exp(-Math.pow((i - 31.5) / width, 2) * 2) * Math.pow(1 - j / 256, 1.7), k = (j * 64 + i) * 4; d.data[k] = 255; d.data[k + 1] = 214; d.data[k + 2] = 142; d.data[k + 3] = 255 * a; }
      x.putImageData(d, 0, 0); beam = f;
    }
    const r = (i, n) => { const v = Math.sin((i + 1) * 12.9898 * n) * 43758.5453; return v - Math.floor(v); }, kinds = [0, 1, 3, 4, 2, 0, 3, 1, 5];
    const k = G.sd / 138, mx = mode === 'm' ? .8 : mode === 't' ? 1.55 : 2.5, my = mode === 'm' ? 1 : mode === 't' ? 1.35 : 1.05, n = mode === 'm' ? 92 : 130, np = mode === 'm' ? 24 : 34, ks = 1 + (k - 1) * .75;
    // petalas que nascem dentro da luz; as primeiras passam bem near da tela
    petals = Array.from({ length: n }, (_, i) => { const near = i < np, an = r(i, 1) * 6.283, v = near ? 560 + r(i, 2) * 420 : 250 + r(i, 2) * 620; return { near, n: kinds[i % 9], x: G.W / 2 + (r(i, 3) - .5) * 44 * k, y: G.sy - 7 + (r(i, 4) - .5) * 80 * k, vx: Math.cos(an) * v * mx, vy: (Math.sin(an) * v - 60) * my, t: near ? 2620 + r(i, 5) * 950 : 2150 + r(i, 5) * 1350, d: near ? 1500 + r(i, 6) * 500 : 2100 + r(i, 6) * 1900, s: (near ? 30 + r(i, 7) * 26 : 11 + r(i, 7) * 15) * ks, a: r(i, 8) * 6.3, va: (r(i, 9) - .5) * 5, f: r(i, 10) * 6.3, vf: 2 + r(i, 11) * 3.4, b: (10 + r(i, 12) * 22) * k, g: (90 + r(i, 13) * 110) * my }; });
  }

  function loop() {
    if (!sceneReady || !cover || phase === 'open') return;
    if (start == null) { drawFrame(-1); return; }
    const t = performance.now() - start;
    drawFrame(t);
    if (t < 8400) raf = requestAnimationFrame(loop);
  }

  function drawFrame(t) {
    const x = ctx, im = images, G = geometry, C = Math.cos, S = Math.sin, { W, H } = G, cx = W / 2, k0 = G.sd / 138, q0 = Math.hypot(cx, H - G.sy) / 492, vy = G.sy + 16 * k0;
    const clamp = (a) => Math.max(0, Math.min(1, a)), ramp = (a, b) => { const k = clamp((t - a) / (b - a)); return k * k * (3 - 2 * k); };
    const e = cover.c * cover.d;
    x.setTransform(1, 0, 0, 1, 0, 0); x.globalAlpha = 1; x.globalCompositeOperation = 'source-over'; x.clearRect(0, 0, canvas.width, canvas.height); x.setTransform(e, 0, 0, e, cover.x * cover.d, cover.y * cover.d);
    const drawPetals = () => {
      petals.forEach((q) => {
        const h = (t - q.t) / 1000, k = (t - q.t) / q.d; if (k <= 0 || k >= 1) return;
        const ar = q.near ? h : (1 - Math.exp(-1.9 * h)) / 1.9, X = q.x + q.vx * ar + q.b * S(h * 1.8 + q.f) * clamp(h), Y = q.y + q.vy * ar + q.g * h * h * .5, grow = q.near ? .25 + 1.5 * h : .3 + .7 * clamp(h * 2.2);
        x.save(); x.globalAlpha = Math.min(1, h * 7) * Math.min(1, (1 - k) * 3.2); x.translate(X, Y); x.rotate(q.a + q.va * h * .7); x.scale(grow, grow * (.22 + .78 * Math.abs(C(h * q.vf + q.f)))); x.drawImage(im.petals, q.n * 100, 0, 100, 100, -q.s, -q.s, q.s * 2, q.s * 2); x.restore();
      }); x.globalAlpha = 1;
    };
    // timeline (s): 0-0.85 ring | 0.6-2.2 copper wave | 1.85-3.3 flap lifts | 2.3-3.4 glowing outlines | 2.15 petals | 2.9-3.75 light fills the screen | 3.75-4.9 invitation appears
    if (t < 3850) {
      const k = clamp((t - 1850) / 1500), lift = t < 0 ? 0 : 1 - Math.pow(1 - k, 2.4), light = t < 0 ? 0 : ramp(1900, 2650), strong = t < 0 ? 0 : ramp(2000, 2850);
      const tip = G.tip - G.r * lift, sy = G.sy - G.r * lift, pulse = 1 + .025 * S(t / 260) * strong, zoomIn = t < 0 ? 0 : Math.pow(clamp((t - 2850) / 1000), 2.2), zm = 1 + .55 * zoomIn;
      const yt = G.T0 * (cx - G.hw) / cx, xa = cx - G.hw, xb = cx + G.hw, qb = 17 * k0, fillAll = () => x.fillRect(-2, -2, W + 4, H + 4);
      const flapPath = (c) => { const dy = qb * (tip + 14) / (cx + 6); c.beginPath(); c.moveTo(-6, -14); c.lineTo(cx - qb, tip - dy); c.quadraticCurveTo(cx, tip + 7 * k0 * Math.min(1, dy / qb), cx + qb, tip - dy); c.lineTo(W + 6, -14); c.closePath(); };
      const openingPath = (c) => { c.moveTo(-1, -2); c.lineTo(xa, yt); c.lineTo(xa, G.yb); c.lineTo(xb, G.yb); c.lineTo(xb, yt); c.lineTo(W + 1, -2); c.closePath(); };
      x.save(); x.translate(cx, vy - 8 * k0); x.scale(zm, zm); x.translate(-cx, -(vy - 8 * k0));
      x.drawImage(im.envelope, 0, 0, W, H);
      if (lift > 0) { // opening: golden lining and white light
        x.save(); x.beginPath(); openingPath(x); x.clip(); x.fillStyle = '#B26E12'; x.fillRect(0, 0, W, G.yb + 10);
        const fw = 390 * k0, fh = 500 * k0; x.drawImage(im.lining, cx - fw / 2, G.yb + 60 * k0 - fh, fw, fh);
        let g = x.createRadialGradient(cx, G.sy + 3, 30 * k0, cx, G.sy + 3, 400 * q0); g.addColorStop(0, 'rgba(60,24,0,0)'); g.addColorStop(.35, 'rgba(60,26,2,.18)'); g.addColorStop(1, 'rgba(34,14,2,.82)'); x.fillStyle = g; fillAll();
        x.shadowColor = 'rgba(30,10,0,.75)'; x.shadowBlur = 34 * e / 2; x.shadowOffsetY = 14 * e / 2; x.fillStyle = '#20344F'; flapPath(x); x.fill(); x.shadowColor = 'transparent';
        g = x.createRadialGradient(cx, G.sy + 10 * k0, 0, cx, G.sy + 10 * k0, 150 * k0); g.addColorStop(0, 'rgba(255,255,255,1)'); g.addColorStop(.36, 'rgba(255,250,236,1)'); g.addColorStop(.62, 'rgba(255,214,132,.75)'); g.addColorStop(1, 'rgba(255,170,60,0)'); x.globalAlpha = ramp(1850, 2150); x.fillStyle = g; fillAll(); x.restore();
      }
      if (light > 0) { // paper warmed by the light
        x.save(); x.beginPath(); x.rect(-2, -2, W + 4, H + 4); openingPath(x); x.clip('evenodd');
        let g = x.createRadialGradient(cx, vy, 20 * k0, cx, vy, 560 * q0); g.addColorStop(0, 'rgba(255,196,120,1)'); g.addColorStop(.45, 'rgba(226,170,120,.9)'); g.addColorStop(1, 'rgba(190,160,150,.35)'); x.globalCompositeOperation = 'multiply'; x.globalAlpha = light * .8; x.fillStyle = g; fillAll();
        g = x.createRadialGradient(cx, vy + 5, 10 * k0, cx, vy + 5, 470 * q0 * pulse); g.addColorStop(0, 'rgba(255,196,96,.95)'); g.addColorStop(.18, 'rgba(236,146,52,.72)'); g.addColorStop(.5, 'rgba(158,82,22,.42)'); g.addColorStop(1, 'rgba(90,40,8,.10)'); x.globalCompositeOperation = 'lighter'; x.globalAlpha = light * .85; x.fillStyle = g; fillAll(); x.restore();
      }
      const revealImage = (image, grad, alpha) => { const v = veil.getContext('2d'), r = veilScale; v.setTransform(1, 0, 0, 1, 0, 0); v.globalCompositeOperation = 'source-over'; v.clearRect(0, 0, veil.width, veil.height); v.drawImage(image, 0, 0, veil.width, veil.height); v.setTransform(r, 0, 0, r, 0, 0); v.globalCompositeOperation = 'destination-in'; v.fillStyle = grad(v); v.fillRect(0, 0, W, H); x.globalAlpha = alpha; x.drawImage(veil, 0, 0, W, H); x.globalAlpha = 1; };
      if (t > 600 && t < 2500) { // copper wave, from the seal outwards
        const r = 60 * k0 + 660 * q0 * clamp((t - 600) / 1650), inner = Math.max(0, r - 250 * q0);
        revealImage(im.copper, (v) => { const g = v.createRadialGradient(cx, G.sy, inner, cx, G.sy, r); g.addColorStop(0, 'rgba(0,0,0,0)'); g.addColorStop(.38, 'rgba(0,0,0,.9)'); g.addColorStop(.80, 'rgba(0,0,0,1)'); g.addColorStop(1, 'rgba(0,0,0,0)'); return g; }, 1);
      }
      if (t > 2300) { // flower outlines turn into threads of light
        const r = 60 * k0 + 540 * q0 * clamp((t - 2300) / 1150);
        x.globalCompositeOperation = 'lighter'; revealImage(im.glow, (v) => { const g = v.createRadialGradient(cx, vy, 0, cx, vy, r); g.addColorStop(0, 'rgba(0,0,0,1)'); g.addColorStop(.82, 'rgba(0,0,0,1)'); g.addColorStop(1, 'rgba(0,0,0,0)'); return g; }, .92 + .08 * S(t / 170)); x.globalCompositeOperation = 'source-over';
      }
      const trim = (path, a, m) => { x.save(); x.lineJoin = 'round'; if (m > 0) { x.shadowColor = 'rgba(255,180,70,' + m + ')'; x.shadowBlur = 18 * e / 2; } x.strokeStyle = 'rgba(' + Math.round(196 + 59 * m) + ',' + Math.round(176 + 54 * m) + ',' + Math.round(140 + 24 * m) + ',' + a + ')'; x.lineWidth = (1.1 + .7 * m) * Math.sqrt(k0); path(); x.stroke(); x.restore(); };
      trim(() => { x.beginPath(); x.moveTo(0, G.yc); x.lineTo(xa, G.yb); x.lineTo(xb, G.yb); x.lineTo(W, G.yc); }, .55 + .4 * light, light * .9);
      if (light > 0) { // flare and rays
        const cy = G.sy + 12 * k0; x.save(); x.globalCompositeOperation = 'screen';
        [[0, 420, 70, .55], [.32, 330, 60, .5], [-.32, 330, 60, .5], [.12, 390, 34, .5], [-.16, 400, 38, .45], [1.0, 230, 60, .4], [-1.0, 230, 60, .4], [1.5, 210, 70, .45], [-1.5, 210, 70, .45], [2.1, 200, 54, .3], [-2.1, 200, 54, .3]].forEach((q, i) => { x.save(); x.translate(cx, cy + 4 * k0); x.rotate(q[0] * (W > H ? 1.25 : 1) + .02 * S(t / 700 + i)); x.globalAlpha = strong * q[3] * (.82 + .18 * S(t / 310 + i * 2)); const l = q[2] * k0; x.drawImage(beam, -l / 2, 0, l, q[1] * (W > H ? k0 * .85 : q0)); x.restore(); });
        const cl = (R, c0, c1, a) => { const g = x.createRadialGradient(cx, cy, 0, cx, cy, R * pulse); g.addColorStop(0, c0); g.addColorStop(.4, c1); g.addColorStop(1, 'rgba(255,150,40,0)'); x.globalAlpha = a; x.fillStyle = g; fillAll(); };
        cl(230 * k0, 'rgba(255,214,140,.95)', 'rgba(255,170,74,.42)', light); cl(105 * k0, 'rgba(255,255,250,1)', 'rgba(255,238,200,.85)', strong); x.restore();
      }
      // top flap, which brightens as it lifts
      x.save(); flapPath(x); x.shadowColor = 'rgba(6,12,24,.6)'; x.shadowBlur = lift > 0 ? 0 : 22 * e / 2; x.shadowOffsetY = 8 * e / 2;
      const mix = (a, b, q) => 'rgb(' + a.map((v, i) => Math.round(v + (b[i] - v) * q)).join(',') + ')', g = x.createLinearGradient(0, 0, 0, tip), tint = t < 0 ? 0 : ramp(1800, 2700);
      g.addColorStop(0, mix([27, 47, 74], [70, 106, 146], tint)); g.addColorStop(.7, mix([38, 64, 96], [112, 150, 188], tint)); g.addColorStop(1, mix([42, 70, 104], [158, 184, 206], tint)); x.fillStyle = g; x.fill(); x.shadowColor = 'transparent'; x.clip();
      x.globalCompositeOperation = 'overlay'; const at = 390 * k0; for (let i = 0; i * at < W; i++) x.drawImage(im.flap, i * at, 0, at + 1, 422 * k0); x.restore();
      trim(() => flapPath(x), .62 + .38 * light, light);
      // seal attached to the flap tip
      const press = t < 0 ? 0 : (t < 130 ? ramp(0, 130) : 1 - ramp(130, 420)), scale = (1 - .05 * press + .05 * lift) * k0, sb = e * k0 / 2;
      x.save(); x.translate(cx, sy); x.scale(scale, scale); x.shadowColor = 'rgba(4,10,24,.6)'; x.shadowBlur = 26 * sb; x.shadowOffsetY = 12 * sb; x.drawImage(im.seal, -69, -69, 138, 138); x.shadowColor = 'transparent'; x.shadowOffsetY = 0;
      if (t > 80 && t < 1900) { // light running around the seal ring
        const p = clamp((t - 90) / 760), fade = 1 - ramp(1150, 1800), a0 = -Math.PI / 2, a1 = a0 - Math.PI * 2 * (p * (2 - p));
        x.globalCompositeOperation = 'screen'; const h = x.createRadialGradient(0, 0, 8, 0, 0, 66); h.addColorStop(0, 'rgba(255,196,96,.10)'); h.addColorStop(.62, 'rgba(255,196,96,.55)'); h.addColorStop(1, 'rgba(255,190,90,0)'); x.globalAlpha = fade * ramp(250, 950); x.fillStyle = h; x.beginPath(); x.arc(0, 0, 66, 0, 7); x.fill();
        x.globalCompositeOperation = 'source-over'; x.globalAlpha = fade; x.lineCap = 'round'; x.shadowColor = '#F7A21E'; [[8, 'rgba(250,170,52,.38)', 24], [4.4, 'rgba(255,190,72,.92)', 14], [1.7, 'rgba(255,240,190,1)', 5]].forEach((q) => { x.lineWidth = q[0]; x.strokeStyle = q[1]; x.shadowBlur = q[2] * sb; x.beginPath(); x.arc(0, 0, 45, a0, a1, true); x.stroke(); });
      }
      if (light > 0) { x.globalCompositeOperation = 'screen'; x.shadowColor = 'transparent'; x.globalAlpha = light * .9; const h = x.createRadialGradient(0, 96, 10, 0, 96, 120); h.addColorStop(0, 'rgba(255,236,196,1)'); h.addColorStop(.4, 'rgba(255,196,116,.55)'); h.addColorStop(1, 'rgba(255,180,90,0)'); x.fillStyle = h; x.beginPath(); x.arc(0, 0, 65, 0, 7); x.fill(); }
      x.restore(); x.restore(); x.globalAlpha = 1; x.globalCompositeOperation = 'source-over';
    }
    // light grows until it fills the screen, then opens from the centre, revealing the invitation
    if (t > 2900 && t < 5100) {
      const R = 60 * k0 + 1150 * q0 * Math.pow(clamp((t - 2900) / 880), 1.8), arrive = ramp(2900, 3250), middle = 1 - ramp(3780, 4450), edge = 1 - ramp(4000, 5050), g = x.createRadialGradient(cx, G.sy + 8, 0, cx, G.sy + 8, t < 3780 ? R : 620 * q0);
      if (t < 3780) { g.addColorStop(0, 'rgba(255,255,255,' + arrive + ')'); g.addColorStop(.42, 'rgba(255,250,236,' + arrive + ')'); g.addColorStop(.66, 'rgba(255,236,196,' + .8 * arrive + ')'); g.addColorStop(.84, 'rgba(255,216,146,' + .34 * arrive + ')'); g.addColorStop(1, 'rgba(255,200,110,0)'); }
      else { g.addColorStop(0, 'rgba(255,253,246,' + middle + ')'); g.addColorStop(.5, 'rgba(255,248,230,' + (middle + edge) / 2 + ')'); g.addColorStop(1, 'rgba(255,236,196,' + edge + ')'); }
      x.fillStyle = g; x.fillRect(-2, -2, W + 4, H + 4);
    }
    if (t > 2100) drawPetals();
  }

  // ---------- background music ----------
  const music = $('music'), sound = $('sound');
  const musicStart = music ? Number(music.dataset.start) : 0;
  let musicWanted = true, musicAway = false, fade = 0;

  function rewind() { music.currentTime = musicStart < music.duration ? musicStart : 0; }

  function playMusic() {
    clearInterval(fade);
    if (music.ended) rewind();
    // Fades in to half volume. iPhones ignore this: there only the phone's own buttons set the volume.
    music.volume = 0;
    fade = setInterval(() => { music.volume = Math.min(.5, music.volume + .025); if (music.volume >= .5) clearInterval(fade); }, 100);
    music.play().catch(() => {}); // if refused, the button still starts it
  }

  function startMusic() {
    if (!music) return;
    sound.hidden = false;
    if (musicWanted && music.paused) playMusic();
  }

  if (music) {
    const show = () => {
      sound.toggleAttribute('data-on', !music.paused);
      sound.setAttribute('aria-label', music.paused ? 'Tocar a música' : 'Pausar a música');
    };
    // The address already carries the starting point (#t=), but not every browser follows it.
    music.addEventListener('loadedmetadata', () => { if (musicStart && Math.abs(music.currentTime - musicStart) > 1) rewind(); });
    music.addEventListener('ended', () => { if ('loop' in music.dataset) { rewind(); music.play().catch(() => {}); } });
    music.addEventListener('play', show);
    music.addEventListener('pause', show);
    music.addEventListener('error', () => { sound.hidden = true; });
    sound.addEventListener('click', () => {
      musicWanted = music.paused;
      if (musicWanted) playMusic(); else music.pause();
    });
    // Silent while the page is in the background: another tab, another app or a locked phone.
    document.addEventListener('visibilitychange', () => {
      if (document.hidden) { musicAway = !music.paused; music.pause(); }
      else if (musicAway) { musicAway = false; playMusic(); }
    });
    addEventListener('pagehide', () => music.pause());
  }

  // ---------- opening and closing ----------
  function finish() {
    clearTimeout(skipTimer); clearTimeout(endTimer); cancelAnimationFrame(raf);
    start = null; opening = false; setPhase('open');
    // The scene takes a lot of memory and is only needed again if the letter is closed.
    canvas.width = canvas.height = 0; images = veil = beam = null; sceneReady = false; requested = '';
    for (const name of Object.keys(cache)) delete cache[name];
  }

  openButton.addEventListener('click', () => {
    if (phase !== 'closed' || opening) return;
    opening = true;
    startMusic(); // browsers only allow sound straight from a tap
    const fallback = setTimeout(() => { if (opening && !sceneReady) finish(); }, 6000);
    ready.then(() => {
      clearTimeout(fallback);
      if (!opening) return;
      opening = false;
      start = performance.now(); cancelAnimationFrame(raf); setPhase('opening'); loop();
      skip.hidden = false;
      skipTimer = setTimeout(() => { skip.hidden = true; }, 3300);
      endTimer = setTimeout(finish, 8500);
    }, () => { clearTimeout(fallback); finish(); });
  });
  skip.addEventListener('click', finish);
  $('reseal').addEventListener('click', () => { scroller.scrollTo({ top: 0, behavior: 'instant' }); start = null; setPhase('closed'); measure(); openButton.focus({ preventScroll: true }); });

  try { new ResizeObserver(measure).observe(root); } catch (e) { addEventListener('resize', measure); }
  setPhase('closed');
  measure();
  revealPage();

  // ---------- RSVP: the server renders every step, this only swaps the fragment in place ----------
  const FAILED = 'Não conseguimos enviar agora. Confira a internet e tente de novo.';

  function scrollToSection(section, behavior) {
    const a = scroller.getBoundingClientRect(), k = a.height / scroller.clientHeight || 1;
    scroller.scrollBy({ top: (section.getBoundingClientRect().top - a.top) / k, behavior });
  }

  function nextSection() {
    let next = root.querySelector('.s1').nextElementSibling;
    while (!next.offsetParent) next = next.nextElementSibling; // the map strip is hidden on computers
    return next;
  }
  // 'auto' follows the CSS, which is smooth unless the visitor prefers reduced motion.
  $('next').addEventListener('click', () => scrollToSection(nextSection(), 'auto'));
  root.querySelector('.see-map').addEventListener('click', (e) => { e.preventDefault(); scrollToSection($('mapa'), 'auto'); });

  function showError(form, text) {
    let box = form.querySelector('[data-client-error]');
    if (!box) {
      box = document.createElement('p');
      box.dataset.clientError = ''; box.setAttribute('role', 'alert');
      box.style.cssText = 'margin:0;padding:12px 16px;background:#FBEDE6;border:1px solid #C98A6B;border-radius:3px;color:#7A2F14;font-size:18px';
      form.querySelector('.send').before(box);
    }
    box.textContent = text;
  }

  async function swap(url, options) {
    const res = await fetch(url, { ...options, credentials: 'same-origin', headers: { 'X-Fragment': '1' } });
    const text = await res.text();
    const next = new DOMParser().parseFromString(text, 'text/html').getElementById('rsvp');
    if (!next) throw new Error('unexpected response ' + res.status);
    $('rsvp').replaceWith(next);
    Turnstile.mount(next);
    if (next.querySelector('.change')) for (const soon of root.querySelectorAll('.soon')) soon.classList.remove('soon'); // already answered
    scrollToSection($('presenca'), 'instant');
  }

  $('presenca').addEventListener('submit', async (e) => {
    const form = e.target, send = form.querySelector('.send');
    e.preventDefault();
    if (send.getAttribute('aria-busy') === 'true') return;
    send.setAttribute('aria-busy', 'true');
    try {
      await Turnstile.ready(form);
      await swap(form.action, { method: 'POST', body: new URLSearchParams(new FormData(form)) });
    } catch (err) {
      send.removeAttribute('aria-busy');
      Turnstile.reset(form);
      showError(form, FAILED);
    }
  });
  $('presenca').addEventListener('click', (e) => {
    const link = e.target.closest('a.change');
    if (!link) return;
    e.preventDefault();
    swap(link.href.split('#')[0]).catch(() => { location.href = link.href; });
  });
  Turnstile.mount($('rsvp'));
})();
