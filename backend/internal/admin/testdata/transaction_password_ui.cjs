const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const source = fs.readFileSync(path.join(__dirname, '../web/static/app.js'), 'utf8');
const start = source.indexOf('  function openUserTransactionPassword(row) {');
const end = source.indexOf('  function userActionButtons(row) {', start);
assert(start > 0 && end > start);

function fixture(allowed = true) {
  const f = {calls: [], notices: [], timers: new Map(), listeners: new Map(), opened: 0, forms: []};
  const form = () => {
    const element = {dataset: {}, input: {value: '', focus() {}}, pre: {textContent: ''}, html: '', history: [],
      querySelector(selector) { return selector === 'pre' ? this.pre : this.input; },
      querySelectorAll(selector) { return [selector === 'pre' ? this.pre : this.input]; },
      addEventListener(type, fn) { this[type] = fn; },
      set innerHTML(value) { this.html = value; this.history.push(value); },
      get innerHTML() { return this.html; }
    };
    return element;
  };
  const listen = (scope) => ({
    addEventListener(type, fn) { f.listeners.set(scope + type, fn); },
    removeEventListener(type) { f.listeners.delete(scope + type); }
  });
  const layer = {
    open(options) {
      f.opened++;
      f.options = options;
      f.form = form();
      f.forms.push(f.form);
      f.button = {hidden: false};
      options.success();
      return f.opened;
    },
    close() { f.options.end(); }
  };
  const context = {
    layer, AbortController,
    has: () => allowed,
    utf8ByteLength: (value) => Buffer.byteLength(value),
    esc: (value) => String(value).replace(/[&<>"']/g, c => ({'&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'}[c])),
    notify: (message) => f.notices.push(message),
    api: (url, options) => {
      f.calls.push({url, ...options});
      return new Promise((resolve, reject) => { f.resolve = resolve; f.reject = reject; });
    },
    document: {
      ...listen('document:'),
      getElementById(id) { return id.startsWith('layui-layer') ? {querySelector: () => f.button} : f.form; }
    },
    window: {
      ...listen('window:'),
      setTimeout(fn, delay) { assert.equal(delay, 60000); const id = f.timers.size + 1; f.timers.set(id, fn); return id; },
      clearTimeout(id) { f.timers.delete(id); }
    }
  };
  vm.createContext(context);
  vm.runInContext(source.slice(start, end) + '\nglobalThis.open = openUserTransactionPassword;', context);
  f.open = () => context.open({id: '42', username: 'fixture <user>'});
  f.submit = (password = 'admin fixture') => {
    f.form.input.value = password;
    return f.options.yes(f.opened);
  };
  return f;
}

test('permission is required before opening the reveal prompt', () => {
  const f = fixture(false); f.open(); assert.equal(f.opened, 0);
});

test('each reveal uses the current administrator password and renders only text', async () => {
  const f = fixture(); f.open();
  assert(!f.options.title.includes('<user>'));
  const pending = f.submit(' admin secret ');
  assert.equal(f.form.input.value, '');
  assert.equal(f.calls[0].url, '/admin/api/users/42/transaction-password/reveal');
  assert.equal(f.calls[0].method, 'POST');
  assert.equal(f.calls[0].cache, 'no-store');
  assert.equal(f.calls[0].body.admin_password, ' admin secret ');
  const secret = ' <img src=x> ';
  const response = {user_id: '42', password: secret};
  f.resolve(response); await pending;
  assert.equal(f.form.pre.textContent, secret);
  assert(f.form.history.every(html => !html.includes(secret)));
  assert.equal(response.password, '');
  assert.equal(f.button.hidden, true);
  await f.submit(); assert.equal(f.calls.length, 1);
  f.options.end();
  assert.equal(f.form.pre.textContent, '');
  assert.equal(f.timers.size, 0);
  assert.equal(f.listeners.size, 0);
  f.open(); await f.submit(''); assert.equal(f.calls.length, 1);
});

test('cancelled in-flight requests cannot display a late response', async () => {
  const f = fixture(); f.open(); const pending = f.submit();
  f.options.cancel();
  assert.equal(f.calls[0].signal.aborted, true);
  const response = {user_id: '42', password: 'late-secret'};
  f.resolve(response); await pending;
  assert.equal(f.form.pre.textContent, '');
  assert.equal(response.password, '');
  assert.equal(f.timers.size, 0);
});

test('failed verification and mismatched users never reveal a value', async () => {
  const f = fixture(); f.open(); let pending = f.submit();
  f.reject(new Error('当前管理员密码错误')); await pending;
  assert.equal(f.form.input.value, '');
  assert.equal(f.form.pre.textContent, '');
  assert.equal(f.form.dataset.submitting, undefined);
  pending = f.submit(); const response = {user_id: '99', password: 'wrong-user-secret'};
  f.resolve(response); await pending;
  assert.equal(f.form.pre.textContent, '');
  assert.equal(response.password, '');
  assert.equal(f.notices.length, 2);
});

test('timeout, tab visibility changes and page navigation clear the displayed value', async () => {
  for (const event of ['timeout', 'document:visibilitychange', 'window:pagehide']) {
    const f = fixture(); f.open(); const pending = f.submit();
    f.resolve({user_id: '42', password: 'visible-secret'}); await pending;
    if (event === 'timeout') [...f.timers.values()][0]();
    else f.listeners.get(event)();
    assert.equal(f.form.pre.textContent, '');
    assert.equal(f.listeners.size, 0);
    assert.equal(f.timers.size, 0);
  }
});
