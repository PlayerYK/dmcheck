const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const source = fs.readFileSync(path.join(__dirname, '../static/app.js'), 'utf8');
const en = require('../static/lang/en.json');

class Element {
  children = [];
  dataset = {};
  style = {};
  value = '';
  classList = { add() {}, remove() {}, toggle() {}, contains: () => false };
  attributes = {};
  setAttribute(key, value) { this.attributes[key] = value; }
  removeAttribute(key) { delete this.attributes[key]; }
  focus() {}
  addEventListener(event, fn) { this['on' + event] = fn; }
  append(child) { this.children.push(child); }
  appendChild(child) {
    this.children = this.children.filter(node => node !== child);
    this.children.push(child);
  }
  replaceChildren(...children) { this.children = children; }
  contains(node) { return this.children.includes(node); }
  querySelector() { return null; }
}

// Run the actual UI event handlers, controlling the network and retry timers.
async function page(requestAnimationFrame = fn => fn(), instantTlds = '', mode = 'cache', saved = '') {
  const elements = new Map(), timers = new Map(), streams = [], requests = [];
  const preferences = new Map();
  if (saved) preferences.set('dq_instant', saved);
  function get(id) {
    if (!elements.has(id)) elements.set(id, new Element());
    return elements.get(id);
  }
  const document = Object.assign(new Element(), {
    documentElement: new Element(), querySelector: get, querySelectorAll: () => [],
    createElement: () => new Element()
  });
  class Stream extends Element {
    constructor(url) {
      super();
      this.params = new URL(url, 'http://localhost').searchParams;
      streams.push(this);
    }
    send(domain, status) { this.onmessage({data: JSON.stringify({domain, status, checked_at: new Date().toISOString()})}); }
    close() { this.closed = true; }
  }
  const fetch = (url, {signal, method, body} = {}) => {
    if (url.startsWith('/lang/')) return Promise.resolve({ok: true, json: () => en});
    if (url === '/api/preview') {
      return new Promise(resolve => {
        let pipe;
        const stream = new ReadableStream({start(controller) { pipe = controller; }});
        requests.push({
          url, signal, method, body: JSON.parse(body),
          send(domain, status, checked_at = new Date().toISOString()) {
            resolve({ok: true, body: stream});
            const source = status === 'skipped' ? undefined : mode;
            pipe.enqueue(new TextEncoder().encode(JSON.stringify({domain, status, checked_at, source}) + '\n'));
          },
          close() { pipe.close(); },
          reject() { resolve({ok: false, status: 429, headers: new Headers({'Retry-After': '10'})}); }
        });
      });
    }
    return new Promise(resolve => requests.push({
      url, signal,
      respond: status => resolve({ok: true, json: () => ({domain: url.split('/').pop(), status})})
    }));
  };
  get('#searchForm').dataset.maxTlds = '100';
  get('#tldEditor').hidden = true;
  get('#instantSettings').hidden = true;
  get('#instantSettings').dataset.tlds = instantTlds;
  get('#instantSettings').dataset.mode = mode;
  get('#resultsSection').hidden = true;
  vm.runInNewContext(source, {
    document, window: new Element(), location: {pathname: '/'}, fetch, ReadableStream, TextDecoder,
    localStorage: {
      getItem: key => preferences.get(key) ?? null,
      setItem: (key, value) => preferences.set(key, value),
      removeItem: key => preferences.delete(key)
    },
    EventSource: Stream, AbortController, URLSearchParams, requestAnimationFrame,
    setTimeout(fn, ms) { timers.set(fn, ms); return fn; }, clearTimeout: fn => timers.delete(fn)
  });
  await flush();
  function submit(keyword, tlds = 'com,net') {
    get('#keyword').value = keyword;
    get('#tldTextarea').value = tlds;
    get('#searchForm').onsubmit({preventDefault() {}});
    return streams.at(-1);
  }
  function tick(ms) {
    const fn = [...timers.keys()].find(key => timers.get(key) === ms);
    assert.ok(fn, 'expected timer at ' + ms + ' ms');
    timers.delete(fn);
    fn();
  }
  function toggle(enabled) {
    get('#instantToggle').checked = enabled;
    get('#instantToggle').onchange();
  }
  function type(value) {
    get('#keyword').value = value;
    get('#keyword').oninput({isComposing: false});
  }
  return {get, document, preferences, streams, requests, timers, submit, tick, toggle, type,
    rows: () => get('#resultsList').children};
}

const flush = () => new Promise(resolve => setImmediate(resolve));

test('the inline editor counts distinct extensions and restores the edit action on Escape', async () => {
  const {get, document, streams} = await page();
  const toggle = get('#tldToggle');
  const box = get('#tldTextarea');
  assert.equal(get('#tldSummary').textContent, '(15)');
  assert.equal(toggle.title, en.selectedTlds.replace('{n}', '15'));
  let focused;
  box.focus = () => { focused = box; };
  toggle.focus = () => { focused = toggle; };
  toggle.onclick({detail: 0});
  assert.equal(focused, box);
  assert.equal(get('#tldAction').textContent, en.tldToggleHide);
  assert.equal(toggle.attributes['aria-expanded'], 'true');
  box.value = 'co.uk, .COM\ncom';
  box.oninput();
  assert.equal(get('#tldSummary').textContent, '(2)');
  box.value = 'com';
  box.oninput();
  assert.equal(get('#tldSummary').textContent, '(1)');
  assert.equal(toggle.title, en.oneTld);
  document.onkeydown({key:'Escape'});
  assert.equal(focused, toggle);
  assert.equal(get('#tldAction').textContent, en.tldToggle);
  assert.equal(toggle.attributes['aria-expanded'], 'false');
  assert.equal(streams.length, 0);
});

test('a pinned suffix counts toward the server limit without double counting duplicates', async () => {
  const {get, submit, streams} = await page();
  const suffixes = Array.from({length: 100}, (_, i) => 'tld' + i).join(',');
  submit('test.com', suffixes);
  assert.equal(streams.length, 0);
  assert.equal(get('#formError').textContent, en.errorTldLimit.replace('{max}', '100'));
  assert.equal(get('#tldEditor').hidden, false);
  const stream = submit('test.tld1', suffixes + ',TLD1');
  assert.equal(stream.params.get('tlds').split(',').length, 100);
  assert.equal(get('#formError').hidden, true);
});

test('a registration date is accompanied by its status and unknowns are counted only when present', async () => {
  const {get, submit, rows} = await page();
  const stream = submit('studio');
  stream.onmessage({data: JSON.stringify({domain: 'studio.com', status: 'registered', registered: '2004-06-18T12:00:00'})});
  stream.onmessage({data: JSON.stringify({domain: 'studio.net', status: 'unknown', no_retry: true})});
  stream.ondone();
  const com = rows()[0];
  assert.deepEqual(com.children[1].children.map(c => c.textContent), ['2004-06-18', en.tagRegistered]);
  assert.ok(com.attributes['aria-label'].includes(en.tagRegistered));
  assert.equal(get('#statsLine').textContent, en.ledgerStatsComplete.replace('{total}', '2').replace('{available}', '0')
    + ' · ' + en.ledgerUnknown.replace('{unknown}', '1'));
});

test('manual search fills the same rows, preserves priority and sorts on done only', async () => {
  const {get, submit, rows, streams} = await page();
  const input = get('#keyword');
  input.value = 'Example.co.uk';
  input.oninput({isComposing: false});
  input.oncompositionend();
  assert.equal(streams.length, 0);

  const stream = submit(input.value, 'com,co.uk,net,COM');
  assert.deepEqual(Object.fromEntries(stream.params), {
    keyword: 'Example', tlds: 'co.uk,com,net', mode: 'summary', stream: 'true', priority: 'co.uk'
  });
  const [pinned, com, net] = rows();
  assert.deepEqual(rows().map(r => r.dataset.domain), ['example.co.uk', 'example.com', 'example.net']);
  assert.equal(get('#progressCount').textContent, '0/3');
  assert.equal(net.onclick, undefined);
  stream.send('example.net', 'available');
  stream.send('example.net', 'unknown');
  stream.send('other.com', 'available');
  stream.send('example.com', 'invalid');
  stream.onmessage({data: 'bad JSON'});
  assert.equal(get('#progressCount').textContent, '1/3');
  assert.equal(rows()[2], net);
  assert.equal(net.className, 'domain-row available');
  stream.send('example.com', 'registered');
  stream.send('example.co.uk', 'reserved');
  assert.equal(get('#snapshotButton').disabled, true);
  stream.ondone();
  assert.equal(rows()[0], pinned);
  assert.equal(rows()[1], net);
  assert.equal(rows()[2], com);
  assert.equal(get('#snapshotButton').disabled, false);
  assert.equal(get('#progressCount').textContent, '3/3');
});

test('old messages, errors and done callbacks cannot mutate a replacement stream', async () => {
  const {submit, rows, get} = await page();
  const a = submit('old');
  const b = submit('new');
  assert.ok(a.closed);
  a.send('new.com', 'available');
  a.onerror();
  a.ondone();
  assert.equal(get('#progressCount').textContent, '0/2');
  assert.equal(get('#errorSection').hidden, true);
  assert.equal(rows()[0].dataset.domain, 'new.com');
  assert.equal(b.params.has('priority'), false);
});

test('deferred placeholders never replace a fast result or a new search', async () => {
  const frames = [];
  const {submit, rows, get} = await page(fn => frames.push(fn));
  const tlds = Array.from({length: 90}, (_, i) => 'suffix' + i);
  const stream = submit('test', tlds.join(','));
  assert.equal(get('#progressCount').textContent, '0/90');
  assert.equal(rows()[32].className, undefined);
  stream.send('test.suffix32', 'registered');
  frames.shift()();
  assert.equal(rows()[32].className, 'domain-row registered');
  assert.equal(rows()[33].className, 'domain-row pending');
  submit('fresh', 'com');
  frames.shift()();
  assert.deepEqual(rows().map(row => row.dataset.domain), ['fresh.com']);
});

test('missing results remain retryable on disconnect or premature done', async () => {
  for (const end of ['onerror', 'ondone']) {
    const {get, streams, submit, rows} = await page();
    const a = submit('test.com');
    a.send('test.com', 'registered');
    a[end]();
    const [com, net] = rows();
    assert.equal(get('#progressCount').textContent, '1/2');
    assert.equal(get('#progressText').textContent, en.progressInterrupted);
    assert.equal(get('#snapshotButton').disabled, true);
    assert.equal(net.className, 'domain-row interrupted');
    get('#retrySearch').onclick();
    const b = streams.at(-1);
    assert.equal(b.params.get('tlds'), 'net');
    assert.equal(b.params.has('priority'), false);
    a.send('test.net', 'registered');
    b.send('test.net', 'available');
    b.ondone();
    assert.equal(rows()[0], com);
    assert.equal(rows()[1], net);
    assert.equal(net.className, 'domain-row available');
    assert.equal(get('#errorSection').hidden, true);
    assert.equal(get('#snapshotButton').disabled, false);
  }
});

test('unknown follow-ups are sequential, bounded and shared with a live drawer', async () => {
  const {submit, rows, requests, get, tick, timers} = await page();
  const a = submit('test.net', 'com,net,org,dev');
  for (const row of rows()) a.send(row.dataset.domain, 'unknown');
  a.ondone();
  tick(600);
  const pinned = rows()[0];
  pinned.onclick();
  assert.equal(requests.length, 1);
  assert.equal(requests[0].url, '/api/whois/test.net');
  assert.equal(timers.size, 0);
  requests[0].respond('available');
  await flush();
  assert.equal(rows()[0], pinned);
  assert.equal(pinned.className, 'domain-row available');
  assert.equal(pinned.onclick, null);
  assert.equal(get('#panelSubtitle').textContent, en.panelLiveDetails);
  for (let i = 1; i < 3; i++) {
    tick(600);
    assert.equal(requests.length, i + 1);
    assert.deepEqual([...timers.values()], [5000]);
    requests[i].respond('unknown');
    await flush();
  }
  assert.equal(timers.size, 0);
});

test('replacement cancels retries and ignores late detail and retry responses', async () => {
  const {get, rows, requests, submit, tick, timers} = await page();
  const a = submit('test');
  a.send('test.com', 'unknown');
  a.send('test.net', 'reserved');
  a.ondone();
  tick(600);
  rows()[0].onclick();
  assert.equal(requests.length, 2);
  submit('another');
  assert.ok(requests.every(r => r.signal.aborted));
  requests.forEach(r => r.respond('available'));
  await flush();
  assert.equal(get('#progressCount').textContent, '0/2');
  assert.notEqual(get('#panelSubtitle').textContent, en.panelLiveDetails);
  assert.ok(![...timers.values()].includes(600));
});

test('a full row count alone never enables sharing without the final event', async () => {
  const {get, submit, streams} = await page();
  const a = submit('test', 'com');
  a.send('test.com', 'registered');
  a.onerror();
  assert.equal(get('#snapshotButton').disabled, true);
  assert.equal(get('#progressText').textContent, en.progressInterrupted);
  get('#retrySearch').onclick();
  assert.equal(streams.at(-1).params.get('tlds'), 'com');
  assert.equal(get('#progressCount').textContent, '0/1');
});

test('live details correct cached status but an inconclusive reply preserves it', async () => {
  const {submit, requests, rows} = await page();
  const stream = submit('test');
  stream.send('test.com', 'registered');
  stream.send('test.net', 'registered');
  stream.ondone();
  const [com, net] = rows();
  com.onclick();
  requests[0].respond('unknown');
  await flush();
  assert.equal(com.className, 'domain-row registered');
  net.onclick();
  requests[1].respond('available');
  await flush();
  assert.equal(net.className, 'domain-row available');
  assert.equal(rows()[0], net);
});

test('a timed-out background check cannot overwrite the unknown status', async () => {
  const {submit, rows, requests, tick} = await page();
  const a = submit('test', 'com');
  a.send('test.com', 'unknown');
  a.ondone();
  tick(600);
  tick(5000);
  assert.equal(requests[0].signal.aborted, true);
  requests[0].respond('available');
  await flush();
  assert.equal(rows()[0].className, 'domain-row unknown');
  assert.equal(typeof rows()[0].onclick, 'function');
});

test('unsupported and rate-limited rows stay available for manual lookup only', async () => {
  const {submit, rows, timers, requests} = await page();
  const stream = submit('example', 'app');
  stream.onmessage({data: JSON.stringify({domain: 'example.app', status: 'unknown', no_retry: true})});
  stream.ondone();
  assert.equal(timers.size, 0);
  rows()[0].onclick();
  assert.equal(requests.length, 1);
  assert.equal(requests[0].url, '/api/whois/example.app');
});

const instantPage = () => page(undefined, 'com,io,ai,co.uk,org');

test('instant checks describe the typing experience and always disclose registry lookups', async () => {
  for (const mode of ['memory', 'cache', 'live']) {
    const {get, document, requests, timers} = await page(undefined, 'com', mode);
    const info = get('#instantInfo');
    const notice = get('#instantNotice');
    assert.equal(info.hidden, mode === 'live');
    assert.equal(notice.hidden, mode !== 'live');
    if (mode === 'live') {
      assert.equal(notice.textContent, en.instantNotice);
      document.onkeydown({key: 'Escape'});
      assert.equal(notice.hidden, false);
    } else {
      assert.equal(notice.textContent, en.instantDescription);
      info.onclick();
      assert.equal(info.attributes['aria-expanded'], 'true');
      assert.equal(notice.hidden, false);
      document.onkeydown({key: 'Escape'});
      assert.equal(info.attributes['aria-expanded'], 'false');
      assert.equal(notice.hidden, true);
    }
    assert.equal(get('#instantToggle').checked, false);
    assert.equal(requests.length, 0);
    assert.equal(timers.size, 0);
  }
});

test('instant checks require opt-in, valid input and a pause after composition', async () => {
  const {get, requests, timers, type, tick, toggle, preferences} = await instantPage();
  assert.equal(get('#instantToggle').checked, false);
  type('typedoff');
  assert.equal(timers.size, 0);
  type('');
  toggle(true);
  assert.equal(preferences.get('dq_instant'), 'cache');
  for (const value of ['ab', 'na..me', 'bad.', 'https://example.com', '中文']) type(value);
  assert.equal(timers.size, 0);
  type('old');
  get('#keyword').oncompositionstart();
  type('abc');
  assert.equal(timers.size, 0);
  get('#keyword').oncompositionend();
  type('abcd');
  type('AB CDE');
  assert.deepEqual([...timers.values()], [350]);
  assert.equal(requests.length, 0);
  tick(350);
  const [req] = requests;
  assert.equal(req.url, '/api/preview');
  assert.equal(req.method, 'POST');
  assert.deepEqual(req.body, {keyword: 'abcde', tlds: ['com', 'ai', 'io'], live: false});
  toggle(false);
  assert.equal(req.signal.aborted, true);
  assert.equal(preferences.size, 0);
  req.send('abcde.com', 'available');
  await flush();
  assert.equal(get('#resultsSection').hidden, true);
  assert.equal(requests.length, 1);
});

test('instant checks target only an allowed compound suffix and cancel on input, editing and hiding', async () => {
  const {get, document, type, toggle, requests, tick, timers} = await instantPage();
  toggle(true);
  type('name.co');
  assert.equal(timers.size, 0);
  assert.equal(requests.length, 0);
  assert.equal(get('#resultsSection').hidden, true);
  type('name.co.uk');
  tick(350);
  assert.deepEqual(requests[0].body.tlds, ['co.uk']);
  type('brand');
  assert.ok(requests[0].signal.aborted);
  tick(350);
  get('#tldTextarea').oninput();
  assert.ok(requests[1].signal.aborted);
  type('more');
  tick(350);
  document.hidden = true;
  document.onvisibilitychange();
  assert.ok(requests[2].signal.aborted);
  assert.equal(get('#resultsSection').hidden, true);
  document.hidden = false;
  type('clear');
  get('#clearBtn').onclick();
  assert.ok(![...timers.values()].includes(350));
});

test('Enter skips debounce and rechecks availability in place before enabling actions', async () => {
  const {get, type, toggle, tick, requests, submit, streams, timers, rows} = await instantPage();
  toggle(true);
  type('abc');
  submit('abc', 'com');
  assert.equal(timers.size, 0);
  assert.equal(requests.length, 0);
  streams[0].send('abc.com', 'registered');
  streams[0].ondone();
  type('hello.com');
  tick(350);
  requests[0].send('hello.com', 'available');
  await flush();
  const first = rows()[0];
  assert.equal(rows().length, 1);
  assert.equal(first.className, 'domain-row unverified');
  assert.equal(first.children[1].children[0].textContent, en.instantUnverified);
  assert.equal(get('#snapshotButton').disabled, true);
  assert.equal(first.onclick, undefined);
  const stream = submit('hello.com', 'com');
  assert.equal(streams.length, 2);
  assert.equal(rows()[0], first);
  stream.send('hello.com', 'available');
  stream.ondone();
  assert.equal(rows()[0].className, 'domain-row available');
  assert.equal(get('#progressCount').textContent, '1/1');
  assert.equal(get('#snapshotButton').disabled, false);
});

test('manual submission joins pending preview and only requests missing or inconclusive rows', async () => {
  const {get, type, toggle, tick, requests, submit, streams, rows} = await instantPage();
  toggle(true);
  type('topic');
  tick(350);
  requests[0].send('topic.com', 'registered');
  await flush();
  const stream = submit('topic', 'com,ai,io,org');
  assert.equal(stream.params.get('tlds'), 'org');
  assert.ok(!requests[0].signal.aborted);
  assert.equal(get('#progressCount').textContent, '1/4');
  stream.send('topic.org', 'available');
  stream.ondone();
  assert.equal(get('#snapshotButton').disabled, true);
  requests[0].send('topic.ai', 'registered');
  requests[0].send('topic.io', 'unknown');
  await flush();
  assert.equal(get('#progressCount').textContent, '3/4');
  assert.equal(streams.length, 2);
  assert.equal(streams[1].params.get('tlds'), 'io');
  streams[1].send('topic.io', 'reserved');
  streams[1].ondone();
  assert.equal(get('#progressCount').textContent, '4/4');
  assert.equal(get('#snapshotButton').disabled, false);
  assert.equal(rows().length, 4);
  assert.equal(requests.length, 1);
});

test('discarded previews never mutate another search, even after promotion', async () => {
  const {get, type, toggle, tick, requests, submit, streams} = await instantPage();
  toggle(true);
  type('old.com');
  tick(350);
  submit('old.com', 'com');
  assert.equal(streams.length, 0);
  submit('fresh', 'com');
  assert.ok(requests[0].signal.aborted);
  requests[0].send('old.com', 'available');
  await flush();
  assert.equal(get('#progressCount').textContent, '0/1');
  assert.equal(streams.length, 1);
});

test('preview limits pause only previews and allow full manual searches without retries', async () => {
  const {get, type, toggle, tick, requests, submit} = await instantPage();
  toggle(true);
  type('limited');
  tick(350);
  requests[0].reject();
  await flush();
  type('newname');
  tick(350);
  assert.equal(get('#resultsSection').hidden, true);
  assert.equal(get('#instantNotice').hidden, true);
  assert.equal(requests.length, 1);
  const stream = submit('newname', 'com,io');
  assert.equal(stream.params.get('tlds'), 'com,io');
});

test('cached rows use the same ledger and keep their DOM identity across Enter', async () => {
  const {get, type, toggle, tick, requests, submit, rows} = await instantPage();
  toggle(true);
  type('alpha');
  tick(350);
  requests[0].send('alpha.ai', 'reserved');
  requests[0].send('alpha.com', 'registered');
  requests[0].send('alpha.io', 'skipped');
  await flush();
  const [com, ai] = rows();
  assert.deepEqual(rows().map(r => r.dataset.domain), ['alpha.com','alpha.ai']);
  assert.equal(com.onclick, undefined);
  assert.equal(get('#progressText').textContent, en.instantCached);
  assert.equal(get('#searchBtn .btn-text').textContent, en.searchAll);
  for (const id of ['#ledgerTitle', '#progressTrack', '#progressCount', '#statsLine', '#snapshotButton']) {
    assert.equal(get(id).hidden, true, id);
  }
  const stream = submit('alpha', 'com,ai,io');
  assert.equal(stream.params.get('tlds'), 'io');
  assert.equal(rows()[0], com);
  assert.equal(rows()[1], ai);
  assert.equal(typeof com.onclick, 'function');
  assert.equal(get('#progressCount').textContent, '2/3');
  assert.equal(get('#searchBtn .btn-text').textContent, en.searchBtn);
  assert.equal(get('#progressTrack').hidden, false);
  assert.equal(get('#progressCount').hidden, false);
  assert.equal(get('#snapshotButton').hidden, true);
  stream.send('alpha.io', 'available');
  stream.ondone();
  assert.equal(get('#statsLine').textContent, en.ledgerStatsComplete.replace('{total}', '3').replace('{available}', '1'));
  assert.equal(get('#statsLine').hidden, false);
  assert.equal(get('#snapshotButton').hidden, false);
  for (const id of ['#progressText', '#progressCount', '#progressTrack']) {
    assert.equal(get(id).hidden, true, id);
  }
});

test('Escape restores a manual batch that completed while previewing another word', async () => {
  const {get, type, toggle, tick, requests, submit, rows, document} = await instantPage();
  toggle(true);
  const old = submit('old', 'com,ai');
  const orig = rows()[0];
  type('alpha');
  tick(350);
  requests[0].send('alpha.com', 'registered');
  await flush();
  old.send('old.com','registered');
  old.send('old.ai','available');
  old.ondone();
  assert.deepEqual(rows().map(r => r.dataset.domain), ['alpha.com']);
  assert.equal(get('#ledgerTitle').textContent,'alpha');
  assert.equal(get('#snapshotButton').disabled, true);
  document.onkeydown({key:'Escape'});
  assert.equal(requests[0].signal.aborted, true);
  assert.deepEqual(rows().map(r => r.dataset.domain), ['old.ai','old.com']);
  assert.equal(rows()[1], orig);
  assert.equal(get('#ledgerTitle').textContent, en.instantPrevious.replace('{name}', 'old'));
  assert.equal(get('#snapshotButton').disabled, false);
  requests[0].send('alpha.ai','available');
  await flush();
  assert.equal(get('#progressCount').textContent, '2/2');
});

test('an empty preview stays silent until the visitor submits', async () => {
  const {get, type, toggle, tick, requests, submit, rows} = await instantPage();
  toggle(true);
  type('empty.com');
  tick(350);
  requests[0].send('empty.com', 'skipped');
  await flush();
  assert.equal(rows().length, 0);
  assert.equal(get('#resultsSection').hidden, true);
  assert.equal(get('#instantNotice').hidden, true);
  assert.equal(get('#formError').hidden, true);
  assert.equal(submit('empty.com', 'com').params.get('tlds'), 'com');
});

test('misses leave the submitted table intact and never pretend to be availability', async () => {
  const {get, type, toggle, tick, requests, submit, rows} = await instantPage();
  toggle(true);
  const old = submit('known','com');
  old.send('known.com','reserved');
  old.ondone();
  const first = rows()[0];
  type('new');
  tick(350);
  requests[0].send('new.com','skipped');
  await flush();
  assert.equal(get('#instantNotice').hidden, true);
  assert.equal(rows()[0], first);
  assert.equal(get('#ledgerTitle').textContent, en.instantPrevious.replace('{name}', 'known'));
  const next = submit('new','com');
  assert.equal(next.params.get('tlds'), 'com');
});

test('missing, expired and future times never count as fresh prechecks', async () => {
  const {type, toggle, tick, requests, submit} = await instantPage();
  toggle(true);
  type('old');
  tick(350);
  requests[0].send('old.com', 'registered', '');
  requests[0].send('old.ai', 'registered', new Date(Date.now() - 60000).toISOString());
  requests[0].send('old.io', 'reserved', new Date(Date.now() + 60000).toISOString());
  await flush();
  const stream = submit('old', 'com,ai,io');
  assert.equal(stream.params.get('tlds'),'com,ai,io');
});

test('memory mode never transmits partial input, can reuse recent submissions and forgets on opt-out', async () => {
  const {get, streams, type, toggle, tick, requests, submit, rows} = await page(undefined, 'com', 'memory');
  toggle(true);
  type('acme');
  tick(350);
  assert.equal(rows().length,0);
  const old = submit('acme','com');
  old.send('acme.com','registered');
  old.ondone();
  type('acmex');
  tick(350);
  type('acme');
  tick(350);
  assert.equal(get('#snapshotButton').disabled,true);
  submit('acme','com');
  assert.equal(streams.length,1);
  assert.equal(get('#snapshotButton').disabled,false);
  toggle(false);
  toggle(true);
  tick(350);
  assert.equal(get('#instantNotice').hidden, true);
  assert.equal(requests.length,0);
});

test('cache consent cannot enable live lookup and backspacing reuses only matching domains', async () => {
  const {get, type, toggle, tick, requests} = await page(undefined,'com,ai','live','cache');
  assert.equal(get('#instantToggle').checked,false);
  toggle(true);
  type('first');
  tick(350);
  assert.equal(requests[0].body.live,true);
  requests[0].send('first.com','registered');
  requests[0].send('first.ai','skipped');
  await flush();
  type('firstx');
  type('first');
  tick(350);
  assert.deepEqual(requests[1].body.tlds,['ai']);
});
