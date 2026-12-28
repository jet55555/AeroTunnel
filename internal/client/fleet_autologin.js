(function () {
  'use strict';
  var CFG = /*__AERO_AUTOLOGIN_CONFIG__*/null;
  if (!CFG || typeof CFG.key !== 'string' || !CFG.key || !Array.isArray(CFG.creds) || !CFG.creds.length) return;
  var KEY = CFG.key;
  var CREDS = CFG.creds;
  var RETRY_MS = Math.max(1, Number(CFG.retry_ms) || 3000);
  var MAX_WAIT_MS = Math.max(RETRY_MS, Number(CFG.max_wait_ms) || 30000);
  var COOLDOWN_MS = Math.max(1, Number(CFG.cooldown_ms) || 300000);
  var startedAt = Date.now();
  var nextTryAt = 0;
  var index = 0;
  var timer = null;
  var stopped = false;
  var avalonFetchPending = false;
  var avalonFetchNextAt = 0;

  function readState() {
    try {
      return JSON.parse(window.sessionStorage.getItem(KEY) || 'null');
    } catch (e) {
      return null;
    }
  }

  function saveAttempt(nextIndex) {
    try {
      window.sessionStorage.setItem(KEY, JSON.stringify({ i: nextIndex, t: Date.now(), n: CREDS.length }));
    } catch (e) {}
  }

  var saved = readState();
  if (saved && saved.n === CREDS.length && typeof saved.i === 'number' && saved.i >= 0 && typeof saved.t === 'number') {
    var age = Date.now() - saved.t;
    if (age >= 0 && age < COOLDOWN_MS) {
      index = Math.floor(saved.i);
      if (index > 0) nextTryAt = Date.now() + Math.min(800, RETRY_MS);
    }
  }

  function isVisible(el) {
    if (!el || el.disabled || el.hidden) return false;
    if (el.getAttribute && el.getAttribute('aria-hidden') === 'true') return false;
    var style = null;
    try { style = window.getComputedStyle ? window.getComputedStyle(el) : null; } catch (e) {}
    if (style && (style.display === 'none' || style.visibility === 'hidden' || style.visibility === 'collapse' || String(style.opacity) === '0')) return false;
    if (typeof el.getClientRects === 'function') {
      var rects = el.getClientRects();
      if (rects && rects.length === 0) return false;
    }
    return true;
  }

  function findPassword() {
    var inputs = document.querySelectorAll('input[type="password"]');
    for (var i = 0; i < inputs.length; i++) {
      if (isVisible(inputs[i])) return inputs[i];
    }
    return null;
  }

  function getForm(pw) {
    return pw.form || (typeof pw.closest === 'function' ? pw.closest('form') : null);
  }

  function findUsername(pw) {
    var form = getForm(pw);
    var scope = form || document;
    var inputs = scope.querySelectorAll('input');
    var best = null;
    var bestScore = -1;
    for (var i = 0; i < inputs.length; i++) {
      var el = inputs[i];
      if (el === pw || !isVisible(el) || el.disabled || el.readOnly) continue;
      var type = String(el.getAttribute('type') || el.type || 'text').toLowerCase();
      if (['password', 'hidden', 'checkbox', 'radio', 'submit', 'button', 'file', 'image', 'reset'].indexOf(type) >= 0) continue;
      var meta = [el.name, el.id, el.getAttribute('autocomplete'), el.placeholder, el.getAttribute('aria-label')].join(' ').toLowerCase();
      var score = /user|account|login|用户名|账号|帐号/.test(meta) ? 2 : 0;
      if (type === 'text' || type === 'email' || type === 'tel' || type === 'search') score += 1;
      if (score > bestScore) {
        best = el;
        bestScore = score;
      }
    }
    return best;
  }

  function setNativeValue(el, value) {
    var proto = null;
    var tag = String(el.tagName || '').toUpperCase();
    if (tag === 'INPUT' && window.HTMLInputElement) proto = window.HTMLInputElement.prototype;
    if (tag === 'TEXTAREA' && window.HTMLTextAreaElement) proto = window.HTMLTextAreaElement.prototype;
    var desc = proto ? Object.getOwnPropertyDescriptor(proto, 'value') : null;
    if (desc && desc.set) desc.set.call(el, value);
    else el.value = value;
    var EventCtor = (el.ownerDocument && el.ownerDocument.defaultView && el.ownerDocument.defaultView.Event) || window.Event || Event;
    el.dispatchEvent(new EventCtor('input', { bubbles: true }));
    el.dispatchEvent(new EventCtor('change', { bubbles: true }));
  }

  function findLoginButton(pw) {
    var sel = 'button,input[type="submit"],input[type="button"],[role="button"],a';
    var scope = getForm(pw) || document;
    var nodes = scope.querySelectorAll(sel);
    var best = null;
    var bestScore = 0;

    function scoreNode(el) {
      if (!isVisible(el) || el.disabled) return 0;
      var tag = String(el.tagName || '').toLowerCase();
      var type = String(el.getAttribute('type') || '').toLowerCase();
      var text = String(el.innerText || el.textContent || el.value || el.getAttribute('aria-label') || el.title || '').replace(/\s+/g, ' ').trim();
      var label = /^(登\s*录|登\s*入|登\s*陆|立即登\s*录|确认登\s*录|log\s*in|sign\s*in|login|submit)$/i.test(text);
      var score = 0;
      if (label) score = Math.max(score, 100);
      if (type === 'submit') score = Math.max(score, 90);
      if (tag === 'button' && type !== 'button' && type !== 'reset') score = Math.max(score, 40);
      return score;
    }

    for (var i = 0; i < nodes.length; i++) {
      var score = scoreNode(nodes[i]);
      if (score > bestScore) {
        best = nodes[i];
        bestScore = score;
      }
    }
    if (best) return best;

    // Pages without a form or with the login control outside it: only click an
    // explicitly login-labelled control, never the first arbitrary page button.
    var all = document.querySelectorAll('button,input[type="submit"],input[type="button"],[role="button"],a');
    for (var j = 0; j < all.length; j++) {
      if (scoreNode(all[j]) >= 100) return all[j];
    }
    return null;
  }

  function attempt(pw) {
    var cred = CREDS[index] || {};
    var username = findUsername(pw);
    if (username) setNativeValue(username, cred.u == null ? '' : String(cred.u));
    setNativeValue(pw, cred.p == null ? '' : String(cred.p));
    var btn = findLoginButton(pw);
    index++;
    saveAttempt(index);
    nextTryAt = Date.now() + RETRY_MS;
    if (btn) {
      btn.click();
      return;
    }
    var form = getForm(pw);
    if (!form) return;
    if (typeof form.requestSubmit === 'function') {
      form.requestSubmit();
    } else if (typeof form.submit === 'function') {
      form.submit();
    } else {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
    }
  }

  function stop() {
    stopped = true;
    if (timer !== null) {
      clearInterval(timer);
      timer = null;
    }
  }

  // ---- Avalon K230 hash-challenge login -------------------------------------
  // The official K230 login page stores a server challenge in a page-level
  // variable populated asynchronously by /get_auth.cgi, then relies on
  // sha256.min.js and page-specific globals before submitting. Firmware builds
  // differ and the page script may not fire through a reverse proxy, which left
  // the login page hanging. Detect the hidden #passwd marker, fetch the
  // challenge ourselves, compute SHA-256 in this script, set the auth cookie and
  // submit the exact form fields the device expects (username + passwd token).

  var SHA_K = [
    0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
    0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
    0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
    0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
    0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
    0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
    0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
    0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2
  ];

  function rotr32(x, n) {
    return ((x >>> n) | (x << (32 - n))) >>> 0;
  }

  function sha256Hex(input) {
    var str = unescape(encodeURIComponent(String(input)));
    var bytes = [];
    var i;
    for (i = 0; i < str.length; i++) bytes.push(str.charCodeAt(i));
    var bitLen = bytes.length * 8;
    bytes.push(0x80);
    while (bytes.length % 64 !== 56) bytes.push(0);
    var hi = Math.floor(bitLen / 4294967296);
    var lo = bitLen >>> 0;
    bytes.push((hi >>> 24) & 255, (hi >>> 16) & 255, (hi >>> 8) & 255, hi & 255);
    bytes.push((lo >>> 24) & 255, (lo >>> 16) & 255, (lo >>> 8) & 255, lo & 255);
    var h = [0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19];
    var w = new Array(64);
    for (var off = 0; off < bytes.length; off += 64) {
      for (i = 0; i < 16; i++) {
        w[i] = ((bytes[off + i * 4] << 24) | (bytes[off + i * 4 + 1] << 16) | (bytes[off + i * 4 + 2] << 8) | bytes[off + i * 4 + 3]) >>> 0;
      }
      for (i = 16; i < 64; i++) {
        var x = w[i - 15], y = w[i - 2];
        var s0 = (rotr32(x, 7) ^ rotr32(x, 18) ^ (x >>> 3)) >>> 0;
        var s1 = (rotr32(y, 17) ^ rotr32(y, 19) ^ (y >>> 10)) >>> 0;
        w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0;
      }
      var a = h[0], b = h[1], c = h[2], d = h[3], e = h[4], f = h[5], g = h[6], hh = h[7];
      for (i = 0; i < 64; i++) {
        var S1 = (rotr32(e, 6) ^ rotr32(e, 11) ^ rotr32(e, 25)) >>> 0;
        var ch = ((e & f) ^ ((~e) & g)) >>> 0;
        var t1 = (hh + S1 + ch + SHA_K[i] + w[i]) >>> 0;
        var S0 = (rotr32(a, 2) ^ rotr32(a, 13) ^ rotr32(a, 22)) >>> 0;
        var maj = ((a & b) ^ (a & c) ^ (b & c)) >>> 0;
        var t2 = (S0 + maj) >>> 0;
        hh = g; g = f; f = e; e = (d + t1) >>> 0;
        d = c; c = b; b = a; a = (t1 + t2) >>> 0;
      }
      h[0] = (h[0] + a) >>> 0; h[1] = (h[1] + b) >>> 0; h[2] = (h[2] + c) >>> 0; h[3] = (h[3] + d) >>> 0;
      h[4] = (h[4] + e) >>> 0; h[5] = (h[5] + f) >>> 0; h[6] = (h[6] + g) >>> 0; h[7] = (h[7] + hh) >>> 0;
    }
    var out = '';
    for (i = 0; i < 8; i++) out += ('00000000' + h[i].toString(16)).slice(-8);
    return out;
  }

  function findAvalonHashForm(pw) {
    if (!pw) return null;
    var form = getForm(pw);
    if (!form || typeof form.querySelectorAll !== 'function') return null;
    var inputs = form.querySelectorAll('input');
    var hidden = null;
    for (var i = 0; i < inputs.length; i++) {
      var el = inputs[i];
      if (el === pw) continue;
      var type = String(el.getAttribute('type') || el.type || '').toLowerCase();
      if (type !== 'hidden') continue;
      var name = String(el.getAttribute('name') || el.name || '');
      var id = String(el.getAttribute('id') || el.id || '');
      if (name === 'passwd' || id === 'passwd') {
        hidden = el;
        break;
      }
    }
    if (!hidden) return null;
    return { form: form, hidden: hidden };
  }

  function avalonAuthURL() {
    var base = (CFG && typeof CFG.auth_url === 'string' && CFG.auth_url) ? CFG.auth_url : 'get_auth.cgi';
    return base + (base.indexOf('?') >= 0 ? '&' : '?') + 'num=' + Date.now();
  }

  function requestAvalonChallenge(callback) {
    if (typeof XMLHttpRequest === 'undefined') {
      callback(new Error('XMLHttpRequest unavailable'));
      return;
    }
    var xhr;
    try { xhr = new XMLHttpRequest(); } catch (e) { callback(e); return; }
    avalonFetchPending = true;
    var done = false;
    function finish(err, challenge) {
      if (done) return;
      done = true;
      avalonFetchPending = false;
      callback(err, challenge);
    }
    try {
      xhr.open('GET', avalonAuthURL(), true);
      xhr.onreadystatechange = function () {
        if (xhr.readyState !== 4) return;
        if (xhr.status >= 200 && xhr.status < 300) {
          var text = String(xhr.responseText || '');
          var m = /"auth"\s*:\s*"([^"]+)"/.exec(text);
          if (m && m[1]) { finish(null, m[1]); return; }
          finish(new Error('get_auth missing challenge'));
          return;
        }
        finish(new Error('get_auth http ' + xhr.status));
      };
      xhr.onerror = function () { finish(new Error('get_auth network error')); };
      xhr.send(null);
    } catch (e) {
      finish(e);
    }
  }

  function submitAvalonHashLogin(pw, hashForm, challenge) {
    var cred = CREDS[index] || {};
    var password = cred.p == null ? '' : String(cred.p);
    if (!password) return;
    var token = challenge + sha256Hex(password).substring(0, 24);
    var form = hashForm.form;
    var username = findUsername(pw);
    if (username) setNativeValue(username, cred.u == null ? '' : String(cred.u));
    setNativeValue(hashForm.hidden, token);
    try { setNativeValue(pw, ''); } catch (e) {}
    if (CFG && typeof CFG.login_url === 'string' && CFG.login_url) {
      try { form.setAttribute('action', CFG.login_url); } catch (e) {}
    }
    try {
      document.cookie = 'auth=' + token + '; path=/; expires=' + new Date(Date.now() + 86400000).toUTCString();
    } catch (e) {}
    try { if (pw.parentNode) pw.parentNode.removeChild(pw); } catch (e) {}
    index++;
    saveAttempt(index);
    nextTryAt = Date.now() + RETRY_MS;
    stopped = true;
    if (timer !== null) {
      clearInterval(timer);
      timer = null;
    }
    try {
      if (window.HTMLFormElement && HTMLFormElement.prototype && typeof HTMLFormElement.prototype.submit === 'function') {
        HTMLFormElement.prototype.submit.call(form);
      } else if (typeof form.submit === 'function') {
        form.submit();
      } else if (typeof form.requestSubmit === 'function') {
        form.requestSubmit();
      }
    } catch (e) {}
  }

  function handleAvalonHashLogin(pw, hashForm, now) {
    var before = index;
    while (index < CREDS.length && !(CREDS[index].p == null ? '' : String(CREDS[index].p))) index++;
    if (index !== before) saveAttempt(index);
    if (index >= CREDS.length) {
      stop();
      return;
    }
    if (now < nextTryAt || avalonFetchPending || now < avalonFetchNextAt) return;
    avalonFetchNextAt = now + RETRY_MS;
    var capturedIndex = index;
    requestAvalonChallenge(function (err, challenge) {
      if (stopped || err || !challenge || index !== capturedIndex || index >= CREDS.length) return;
      submitAvalonHashLogin(pw, hashForm, challenge);
    });
  }

  function tick() {
    if (stopped) return;
    var now = Date.now();
    if (index >= CREDS.length || now - startedAt >= MAX_WAIT_MS) {
      stop();
      return;
    }
    var pw = findPassword();
    if (!pw || now < nextTryAt) return;
    var hashForm = findAvalonHashForm(pw);
    if (hashForm) {
      handleAvalonHashLogin(pw, hashForm, now);
      return;
    }
    attempt(pw);
  }

  function start() {
    if (timer !== null || stopped) return;
    timer = setInterval(tick, 250);
    tick();
  }

  if (document.readyState === 'loading' && typeof document.addEventListener === 'function') {
    document.addEventListener('DOMContentLoaded', start, { once: true });
  } else {
    start();
  }
})();
