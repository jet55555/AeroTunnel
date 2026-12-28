'use strict';

// 零依赖的浏览器行为回归：用最小 Fake DOM 执行真实注入脚本 fleet_autologin.js。
// 覆盖：空密码提交、动态表单轮询、失败后有限重试、页面刷新后的尝试序持久化、精确按钮选择、原生事件。
const assert = require('assert');
const crypto = require('crypto');
const fs = require('fs');
const vm = require('vm');

const scriptPath = process.argv[2] || require('path').join(__dirname, '..', 'fleet_autologin.js');
const template = fs.readFileSync(scriptPath, 'utf8');
const MARKER = '/*__AERO_AUTOLOGIN_CONFIG__*/null';
assert.ok(template.includes(MARKER), 'injected script must keep the config marker');
assert.ok(!template.includes('P!==\'\''), 'empty-password submission guard must be gone');

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function waitFor(predicate, label, timeoutMs = 2500) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (predicate()) return;
    await sleep(10);
  }
  throw new Error('timed out waiting for ' + label);
}

class FakeEvent {
  constructor(type, options = {}) {
    this.type = type;
    this.bubbles = !!options.bubbles;
    this.cancelable = !!options.cancelable;
    this.defaultPrevented = false;
    this.target = null;
  }
  preventDefault() {
    if (this.cancelable) this.defaultPrevented = true;
  }
}

class FakeElement {
  constructor(doc, tag) {
    this.ownerDocument = doc;
    this.tagName = String(tag).toUpperCase();
    this.attrs = {};
    this.children = [];
    this.parentNode = null;
    this.listeners = {};
    this.textContent = '';
    this.disabled = false;
    this.hidden = false;
    this.readOnly = false;
    this.clickCount = 0;
  }
  get id() { return this.attrs.id || ''; }
  get name() { return this.attrs.name || ''; }
  get placeholder() { return this.attrs.placeholder || ''; }
  get title() { return this.attrs.title || ''; }
  get innerText() { return this.textContent; }
  get type() {
    if (this.tagName === 'BUTTON') return this.attrs.type || 'submit';
    if (this.tagName === 'INPUT') return String(this.attrs.type || 'text').toLowerCase();
    return this.attrs.type || '';
  }
  get form() {
    let node = this.parentNode;
    while (node) {
      if (node.tagName === 'FORM') return node;
      node = node.parentNode;
    }
    return null;
  }
  getAttribute(name) {
    const key = String(name).toLowerCase();
    return Object.prototype.hasOwnProperty.call(this.attrs, key) ? String(this.attrs[key]) : null;
  }
  setAttribute(name, value) { this.attrs[String(name).toLowerCase()] = String(value); }
  appendChild(child) {
    child.parentNode = this;
    this.children.push(child);
    return child;
  }
  removeChild(child) {
    const idx = this.children.indexOf(child);
    if (idx >= 0) {
      this.children.splice(idx, 1);
      child.parentNode = null;
    }
    return child;
  }
  closest(selector) {
    if (String(selector).toLowerCase() !== 'form') return null;
    return this.form;
  }
  getClientRects() { return this.hidden ? [] : [{ width: 120, height: 24 }]; }
  addEventListener(type, fn) {
    if (!this.listeners[type]) this.listeners[type] = [];
    this.listeners[type].push(fn);
  }
  dispatchEvent(event) {
    if (!event.target) event.target = this;
    this.ownerDocument.events.push({ target: this, type: event.type });
    const list = this.listeners[event.type] || [];
    for (const fn of list.slice()) fn.call(this, event);
    if (event.bubbles && this.parentNode) this.parentNode.dispatchEvent(event);
    return !event.defaultPrevented;
  }
  click() {
    if (this.disabled) return;
    this.clickCount++;
    this.ownerDocument.clicks.push(this);
    const ev = new FakeEvent('click', { bubbles: true, cancelable: true });
    this.dispatchEvent(ev);
    if (typeof this.onclick === 'function') this.onclick.call(this, ev);
    if (this.tagName === 'BUTTON' && this.type === 'submit' && this.form && !ev.defaultPrevented) {
      this.form.requestSubmit();
    }
  }
  requestSubmit() {
    if (typeof this._onSubmit === 'function') {
      this._onSubmit();
      return;
    }
    this.dispatchEvent(new FakeEvent('submit', { bubbles: true, cancelable: true }));
  }
  submit() { this.requestSubmit(); }
  querySelectorAll(selector) {
    const out = [];
    const walk = (node) => {
      for (const child of node.children) {
        if (matchesSelector(child, selector)) out.push(child);
        walk(child);
      }
    };
    walk(this);
    return out;
  }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  matchesSelector(selector) {
    return String(selector).split(',').some((part) => {
      const s = part.trim();
      const m = s.match(/^([a-z0-9]+)?(?:\[([a-z0-9-]+)(?:="([^"]*)")?\])?$/i);
      if (!m) return false;
      if (m[1] && this.tagName !== m[1].toUpperCase()) return false;
      if (m[2]) {
        const actual = this.getAttribute(m[2]);
        if (actual === null) return false;
        if (m[3] !== undefined && actual !== m[3]) return false;
      }
      return true;
    });
  }
}

function matchesSelector(el, selector) { return el.matchesSelector(selector); }

class FakeInput extends FakeElement {
  constructor(doc, tag = 'input') {
    super(doc, tag);
    this._value = '';
  }
  get value() { return this._value; }
  set value(v) { this._value = String(v); }
}
class FakeTextArea extends FakeInput {}
Object.defineProperty(FakeInput.prototype, 'value', {
  configurable: true,
  enumerable: true,
  get() { return this._value; },
  set(v) { this._value = String(v); },
});

class FakeStorage {
  constructor() { this.data = new Map(); }
  getItem(key) { return this.data.has(key) ? this.data.get(key) : null; }
  setItem(key, value) { this.data.set(key, String(value)); }
  removeItem(key) { this.data.delete(key); }
}

class FakeDocument {
  constructor(readyState = 'complete') {
    this.readyState = readyState;
    this.defaultView = null;
    this.root = new FakeElement(this, 'body');
    this.events = [];
    this.clicks = [];
    this.listeners = {};
  }
  createElement(tag) {
    const t = String(tag).toLowerCase();
    if (t === 'input') return new FakeInput(this, t);
    if (t === 'textarea') return new FakeTextArea(this, t);
    return new FakeElement(this, t);
  }
  appendChild(child) { return this.root.appendChild(child); }
  querySelectorAll(selector) { return this.root.querySelectorAll(selector); }
  querySelector(selector) { return this.root.querySelector(selector); }
  getElementById(id) {
    const walk = (node) => {
      for (const child of node.children) {
        if (child.attrs.id === id) return child;
        const found = walk(child);
        if (found) return found;
      }
      return null;
    };
    return walk(this.root);
  }
  addEventListener(type, fn) {
    if (!this.listeners[type]) this.listeners[type] = [];
    this.listeners[type].push(fn);
  }
  fire(type) {
    for (const fn of (this.listeners[type] || []).slice()) fn.call(this, new FakeEvent(type));
  }
}

function el(doc, tag, attrs = {}, text = '') {
  const node = doc.createElement(tag);
  for (const [key, value] of Object.entries(attrs)) {
    if (key === 'value') node.value = value;
    else node.setAttribute(key, value);
  }
  node.textContent = text;
  return node;
}

function addLoginForm(doc, onAttempt, options = {}) {
  const form = el(doc, 'form');
  const decoy = el(doc, 'button', { type: 'button' }, '重启矿机');
  const user = el(doc, 'input', { type: 'text', name: 'username', autocomplete: 'username' });
  const pass = el(doc, 'input', { type: 'password', name: 'password', autocomplete: 'current-password' });
  const btn = el(doc, 'button', { type: 'button' }, options.buttonText || '登 录');
  doc.root.appendChild(form);
  form.appendChild(decoy);
  form.appendChild(user);
  form.appendChild(pass);
  form.appendChild(btn);
  if (options.onSubmit) form._onSubmit = () => options.onSubmit({ user, pass, form });
  btn.onclick = () => onAttempt({ user, pass, form });
  return { form, decoy, user, pass, btn };
}

function boot(doc, storage, config, setupCode = '') {
  const intervals = new Set();
  const sandbox = {
    document: doc,
    sessionStorage: storage,
    Event: FakeEvent,
    HTMLInputElement: FakeInput,
    HTMLTextAreaElement: FakeTextArea,
    getComputedStyle(node) {
      return {
        display: node.hidden ? 'none' : 'block',
        visibility: node.hidden ? 'hidden' : 'visible',
        opacity: '1',
      };
    },
    setInterval(fn, ms) {
      const id = setInterval(fn, ms);
      intervals.add(id);
      return id;
    },
    clearInterval(id) {
      intervals.delete(id);
      clearInterval(id);
    },
    setTimeout,
    clearTimeout,
    console,
  };
  sandbox.window = sandbox;
  sandbox.self = sandbox;
  doc.defaultView = sandbox;
  const context = vm.createContext(sandbox);
  if (setupCode) new vm.Script(setupCode, { filename: 'mock-miner-page.js' }).runInContext(context);
  const code = template.replace(MARKER, JSON.stringify(config));
  new vm.Script(code, { filename: 'fleet_autologin.js' }).runInContext(context);
  return {
    context,
    stop() {
      for (const id of Array.from(intervals)) clearInterval(id);
      intervals.clear();
    },
  };
}

function config(creds, key = 'aero_autologin_192.168.2.50', extra = {}) {
  return {
    key,
    creds,
    retry_ms: 35,
    max_wait_ms: 2500,
    cooldown_ms: 60000,
    auth_url: '/api/fleet/webproxy/192.168.8.214/get_auth.cgi',
    login_url: '/api/fleet/webproxy/192.168.8.214/login.cgi',
    ...extra,
  };
}

function eventTypes(doc, node) {
  return doc.events.filter((e) => e.target === node).map((e) => e.type);
}

async function testEmptyPasswordAndButtonSelection() {
  const doc = new FakeDocument();
  const storage = new FakeStorage();
  const submissions = [];
  const ui = addLoginForm(doc, ({ user, pass }) => {
    submissions.push([user.value, pass.value]);
    if (pass.value === '') pass.hidden = true; // 阿瓦隆空密码登录成功的模拟
  });
  const run = boot(doc, storage, config([{ u: 'root', p: '' }]));
  try {
    await waitFor(() => submissions.length === 1, 'empty-password submission');
    assert.deepStrictEqual(submissions[0], ['root', '']);
    assert.strictEqual(ui.btn.clickCount, 1, 'login button must be clicked');
    assert.strictEqual(ui.decoy.clickCount, 0, 'unrelated page button must never be clicked');
    const pe = eventTypes(doc, ui.pass);
    assert.ok(pe.includes('input') && pe.includes('change'), 'password needs native input/change events: ' + pe);
    const ue = eventTypes(doc, ui.user);
    assert.ok(ue.includes('input') && ue.includes('change'), 'username needs native input/change events: ' + ue);
    await sleep(180);
    assert.strictEqual(submissions.length, 1, 'successful empty-password login must not retry');
  } finally {
    run.stop();
  }
}

async function testDynamicFormPolling() {
  const doc = new FakeDocument('complete');
  const storage = new FakeStorage();
  const submissions = [];
  const run = boot(doc, storage, config([{ u: 'root', p: 'root' }]));
  try {
    await sleep(90);
    addLoginForm(doc, ({ user, pass }) => {
      submissions.push([user.value, pass.value]);
      pass.hidden = true;
    });
    await waitFor(() => submissions.length === 1, 'dynamically rendered login form');
    assert.deepStrictEqual(submissions[0], ['root', 'root']);
  } finally {
    run.stop();
  }
}

async function testLimitedFallbackAttempts() {
  const doc = new FakeDocument();
  const storage = new FakeStorage();
  const submissions = [];
  const ui = addLoginForm(doc, ({ user, pass }) => {
    submissions.push([user.value, pass.value]);
    if (pass.value === '') pass.hidden = true;
  });
  const run = boot(doc, storage, config([{ u: 'root', p: 'root' }, { u: 'root', p: '' }]));
  try {
    await waitFor(() => submissions.length === 2, 'root/root then root/empty fallback');
    assert.deepStrictEqual(submissions, [['root', 'root'], ['root', '']]);
    await sleep(180);
    assert.strictEqual(submissions.length, 2, 'all candidates exhausted: no more submissions');
    assert.strictEqual(ui.btn.clickCount, 2);
  } finally {
    run.stop();
  }
}

async function testAttemptIndexSurvivesReload() {
  const storage = new FakeStorage();
  const first = [];
  const doc1 = new FakeDocument();
  const ui1 = addLoginForm(doc1, ({ user, pass }) => first.push([user.value, pass.value]));
  const run1 = boot(doc1, storage, config([{ u: 'root', p: 'root' }, { u: 'root', p: '' }]));
  try {
    await waitFor(() => first.length === 1, 'first candidate attempt');
    assert.deepStrictEqual(first[0], ['root', 'root']);
    assert.strictEqual(ui1.pass.hidden, false);
  } finally {
    run1.stop();
  }

  const second = [];
  const doc2 = new FakeDocument();
  addLoginForm(doc2, ({ user, pass }) => {
    second.push([user.value, pass.value]);
    if (pass.value === '') pass.hidden = true;
  });
  const run2 = boot(doc2, storage, config([{ u: 'root', p: 'root' }, { u: 'root', p: '' }]));
  try {
    await waitFor(() => second.length === 1, 'fallback after simulated page reload');
    assert.deepStrictEqual(second[0], ['root', ''], 'reloaded login page must continue at next candidate');
    await sleep(180);
    assert.strictEqual(second.length, 1);
  } finally {
    run2.stop();
  }
}

async function testRequestSubmitFallback() {
  const doc = new FakeDocument();
  const storage = new FakeStorage();
  const submissions = [];
  const ui = addLoginForm(doc, () => { throw new Error('button handler must not be used'); }, {
    onSubmit: ({ user, pass }) => {
      submissions.push([user.value, pass.value]);
      pass.hidden = true;
    },
  });
  ui.btn.remove ? ui.btn.remove() : (ui.form.children = ui.form.children.filter((x) => x !== ui.btn));
  const run = boot(doc, storage, config([{ u: 'root', p: '' }]));
  try {
    await waitFor(() => submissions.length === 1, 'form.requestSubmit fallback without button');
    assert.deepStrictEqual(submissions[0], ['root', '']);
  } finally {
    run.stop();
  }
}

async function testAvalonHashLoginFetchesChallengeAndSubmitsDirectly() {
  const doc = new FakeDocument();
  const storage = new FakeStorage();
  const submissions = [];
  const xhrRequests = [];
  let cookieValue = '';
  Object.defineProperty(doc, 'cookie', {
    configurable: true,
    get() { return cookieValue; },
    set(v) { cookieValue = String(v); },
  });
  const ui = addLoginForm(doc, () => {}, {
    onSubmit: ({ user, form }) => {
      const hidden = form.querySelectorAll('input').filter((i) => i.name === 'passwd' && i.type === 'hidden')[0];
      submissions.push({
        user: user.value,
        token: hidden ? hidden.value : '',
        action: form.getAttribute('action'),
        passwordAttached: form.children.indexOf(ui.pass) >= 0,
        clickCount: ui.btn.clickCount,
      });
    },
  });
  // Mimic official Avalon K230 login.html: visible password input plus separate
  // hidden input named/id passwd. The page script is intentionally NOT used: the
  // auto-login script must fetch get_auth.cgi and submit the hash token itself.
  const hidden = el(doc, 'input', { type: 'hidden', id: 'passwd', name: 'passwd' });
  ui.form.setAttribute('action', 'login.cgi');
  ui.form.appendChild(hidden);
  ui.user.setAttribute('id', 'username');
  ui.pass.setAttribute('id', 'password');
  ui.btn.setAttribute('type', 'submit');
  ui.btn.textContent = 'Login';

  class FakeXHR {
    constructor() { this.readyState = 0; this.status = 0; this.responseText = ''; }
    open(method, url) {
      this.method = method;
      this.url = String(url);
      this.readyState = 1;
      xhrRequests.push({ method, url: this.url });
    }
    send() {
      setTimeout(() => {
        this.status = 200;
        this.readyState = 4;
        this.responseText = 'getAuthCallback ({ "auth":"CHALLENGE-42", "code":"smoke", });';
        if (typeof this.onreadystatechange === 'function') this.onreadystatechange();
      }, 15);
    }
  }

  const run = (() => {
    const intervals = new Set();
    const sandbox = {
      document: doc,
      sessionStorage: storage,
      Event: FakeEvent,
      HTMLInputElement: FakeInput,
      HTMLTextAreaElement: FakeTextArea,
      XMLHttpRequest: FakeXHR,
      getComputedStyle(node) { return { display: node.hidden ? 'none' : 'block', visibility: node.hidden ? 'hidden' : 'visible', opacity: '1' }; },
      setInterval(fn, ms) { const id = setInterval(fn, ms); intervals.add(id); return id; },
      clearInterval(id) { intervals.delete(id); clearInterval(id); },
      setTimeout, clearTimeout, console,
    };
    sandbox.window = sandbox;
    sandbox.self = sandbox;
    doc.defaultView = sandbox;
    const context = vm.createContext(sandbox);
    new vm.Script(template.replace(MARKER, JSON.stringify(config([
      { u: 'root', p: 'root' },
      { u: 'root', p: '' },
    ], 'aero_autologin_192.168.8.214'))), { filename: 'fleet_autologin.js' }).runInContext(context);
    return {
      context,
      stop() { for (const id of Array.from(intervals)) clearInterval(id); intervals.clear(); },
    };
  })();
  try {
    await waitFor(() => submissions.length === 1, 'Avalon direct hash-login submission');
    const expectedHash = crypto.createHash('sha256').update('root').digest('hex').substring(0, 24);
    const expectedToken = 'CHALLENGE-42' + expectedHash;
    assert.strictEqual(xhrRequests.length, 1);
    assert.ok(xhrRequests[0].url.indexOf('/api/fleet/webproxy/192.168.8.214/get_auth.cgi?num=') === 0, xhrRequests[0].url);
    assert.strictEqual(submissions[0].user, 'root');
    assert.strictEqual(submissions[0].token, expectedToken);
    assert.strictEqual(submissions[0].action, '/api/fleet/webproxy/192.168.8.214/login.cgi');
    assert.strictEqual(submissions[0].passwordAttached, false, 'plaintext password input must be removed before submit');
    assert.strictEqual(submissions[0].clickCount, 0, 'K230 login must not depend on page click handler');
    assert.ok(cookieValue.indexOf('auth=' + expectedToken) === 0, cookieValue);
    await sleep(180);
    assert.strictEqual(submissions.length, 1, 'Avalon hash login should not retry after submit');
    assert.strictEqual(xhrRequests.length, 1, 'empty fallback credential must be skipped on K230 login page');
  } finally {
    run.stop();
  }
}

async function testLegacyAvalonPasswordIdIsNotMistakenForHashLogin() {
  const doc = new FakeDocument();
  const storage = new FakeStorage();
  const submissions = [];
  const ui = addLoginForm(doc, ({ user, pass }) => {
    submissions.push([user.value, pass.value]);
    pass.hidden = true;
  });
  // Older Avalon index.html uses id="passwd" directly on the visible password
  // field and has no globalAuth. It must keep the normal fill-and-click path.
  ui.user.setAttribute('id', 'username');
  ui.pass.setAttribute('id', 'passwd');
  const run = boot(doc, storage, config([{ u: 'root', p: 'root' }]));
  try {
    await waitFor(() => submissions.length === 1, 'legacy Avalon #passwd login');
    assert.deepStrictEqual(submissions[0], ['root', 'root']);
    assert.strictEqual(ui.btn.clickCount, 1);
  } finally {
    run.stop();
  }
}

(async () => {
  await testEmptyPasswordAndButtonSelection();
  await testDynamicFormPolling();
  await testLimitedFallbackAttempts();
  await testAttemptIndexSurvivesReload();
  await testRequestSubmitFallback();
  await testAvalonHashLoginFetchesChallengeAndSubmitsDirectly();
  await testLegacyAvalonPasswordIdIsNotMistakenForHashLogin();
  console.log('autologin harness: 7 scenarios passed');
})().catch((err) => {
  console.error(err && err.stack ? err.stack : err);
  process.exitCode = 1;
});
