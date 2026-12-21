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

  // K230 Avalon login.html schedules get_auth.cgi one second after load and
  // validates submit as globalAuth + sha256(password)[:24]. Clicking before
  // globalAuth is populated submits a bad hash. The page's globalAuth binding
  // is shared with this classic script; wait for it instead of guessing by
  // timing. Its own checkLogin rejects empty passwords with alert(), so skip
  // empty candidates for this hash-challenge form.
  function avalonHashAuthState(pw) {
    var marker = document.getElementById ? document.getElementById('passwd') : null;
    // Legacy Avalon index.html uses id="passwd" on the visible password input.
    // Only a separate hidden #passwd plus top-level globalAuth marks K230 hash login.
    if (!marker || marker === pw || String(marker.type || '').toLowerCase() !== 'hidden') return 'none';
    try {
      if (typeof globalAuth === 'undefined') return 'wait';
      return globalAuth ? 'ready' : 'wait';
    } catch (e) {
      return 'wait';
    }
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
    var authState = avalonHashAuthState(pw);
    if (authState === 'wait') return;
    if (authState === 'ready') {
      var before = index;
      while (index < CREDS.length && !(CREDS[index].p == null ? '' : String(CREDS[index].p))) index++;
      if (index !== before) saveAttempt(index);
      if (index >= CREDS.length) {
        stop();
        return;
      }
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
