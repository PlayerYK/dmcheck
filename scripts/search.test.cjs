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
  classList = { add() {}, remove() {}, contains: () => false };
  setAttribute() {}
  removeAttribute() {}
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
async function page(requestAnimationFrame = fn => fn()) {
  const elements = new Map(), timers = new Map(), streams = [], requests = [];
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
    send(domain, status) { this.onmessage({data: JSON.stringify({domain, status})}); }
    close() { this.closed = true; }
  }
  const fetch = (url, {signal} = {}) => {
    if (url.startsWith('/lang/')) return Promise.resolve({ok: true, json: () => en});
    return new Promise(resolve => requests.push({
      url, signal,
      respond: status => resolve({ok: true, json: () => ({domain: url.split('/').pop(), status})})
    }));
  };
  get('#tldEditor').hidden = true;
  vm.runInNewContext(source, {
    document, location: {pathname: '/'}, localStorage: {getItem: () => null}, fetch,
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
  return {get, streams, requests, timers, submit, tick, rows: () => get('#resultsList').children};
}

const flush = () => new Promise(resolve => setImmediate(resolve));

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
