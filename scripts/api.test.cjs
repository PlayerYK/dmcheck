const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { commandBody, curlCommand, simulate } = require('../static/api.js');
const spec = require('../static/openapi.json');
const operation = spec.paths['/api/v1/check'].post;
const read = file => fs.readFileSync(path.join(__dirname, '../static', file), 'utf8');
const html = read('api.html');
const mock = (input, scenario = '') => simulate(commandBody(input), scenario);

test('playground is isolated from live requests and has no credential input', () => {
  assert.match(html, /connect-src 'none'/);
  assert.match(html, /form-action 'none'/);
  assert.doesNotMatch(html, /<(?:form|input|iframe)\b|https?:\/\//i);
  assert.doesNotMatch(read('api.js'), /fetch\(|XMLHttpRequest|EventSource|WebSocket|sendBeacon|\.innerHTML/);
  assert.match(html, /href="\/openapi\.json"/);
});

test('public API docs explain authentication without suggesting how to get a token', () => {
  for (const doc of [html, JSON.stringify(spec)]) {
    assert.doesNotMatch(doc, /mailto:|contact (?:the )?(?:site )?operator|contact link|ask the operator|request a token|sign up|\/admin\//i);
  }
});

test('the initial playground request and success response match OpenAPI', () => {
  const initial = html.match(/<textarea id="domains"[^>]*>([^<]+)<\/textarea>/)[1];
  assert.deepEqual(JSON.parse(commandBody(initial)), operation.requestBody.content['application/json'].example);
  const examples = operation.responses[200].content['application/json'].examples;
  assert.deepEqual(mock(initial), { status: 200, body: examples.success.value });
  assert.deepEqual(mock('example.com\nbad').body, examples.partial.value);
});

test('mock matches ordered, normalized results and per-domain errors', () => {
  const { results } = mock(' EXAMPLE.COM. \nA.co.uk\nn.io\nexample.com\nBAD.\nsub.a.com\nK.com').body;
  assert.deepEqual(results.map(row => row.index), [0, 1, 2, 3, 4, 5, 6]);
  assert.deepEqual(results[3], { ...results[0], index: 3 });
  assert.deepEqual(results.map(row => row.status), ['registered', 'available', 'reserved', 'registered', 'unknown', 'registered', 'unknown']);
  assert.deepEqual(results.slice(4).map(row => row.error), ['invalid_domain', undefined, 'invalid_domain']);
  assert.equal(results[4].domain, 'BAD');
  for (const row of results) {
    assert.equal('checked_at' in row, row.status !== 'unknown');
    assert.equal('error' in row, row.status === 'unknown');
  }
  assert.deepEqual(mock('sample.net', 'timeout').body.results[0],
    { index: 0, domain: 'sample.net', status: 'unknown', error: 'timeout' });
  assert.equal(mock('sample.ai').body.results[0].status, 'registered');
  assert.equal(mock('sample.ai', 'unsupported_suffix').body.results[0].error, 'unsupported_suffix');
});

test('batch limits apply before deduplication, body size before input validation', () => {
  assert.equal(mock(' \n ').status, 400);
  assert.equal(mock('example.com\n'.repeat(20)).status, 200);
  assert.equal(mock('example.com\n'.repeat(21)).status, 400);
  const max = 'x'.repeat(8192 - commandBody('x').length + 1);
  assert.equal(mock(max).status, 200);
  assert.equal(mock(max + 'x').status, 413);
});

test('every JSON error example and simulated header matches the spec', () => {
  for (const [code, response] of Object.entries(operation.responses)) {
    if (code === '200' || !response.content) continue;
    assert.ok(html.includes('value="' + code + '"'));
    const result = mock('example.com', code);
    assert.equal(result.status, Number(code));
    assert.deepEqual(result.body, response.content['application/json'].example);
    if (response.headers) {
      const [name, value] = result.header.split(': ');
      assert.ok(name in response.headers);
      if (name === 'Retry-After') assert.ok(Number(value) > 0);
      else assert.equal(value, response.headers[name].schema.example);
    }
  }
});

test('cURL uses client variables and data stays inside a single shell argument', () => {
  const input = "demo' $HOME \\" + '" 🙂.net';
  const body = commandBody(input);
  assert.doesNotMatch(body, /'|[^\x20-\x7e]/);
  assert.deepEqual(JSON.parse(body), { domains: [input] });
  const command = curlCommand(body);
  assert.match(command, /"\$DMCHECK_BASE_URL\/api\/v1\/check"/);
  assert.match(command, /printf 'Authorization: Bearer %s\\n' "\$DMCHECK_API_KEY" \|/);
  assert.match(command, /-H @-/);
  assert.doesNotMatch(command, /-H .*DMCHECK_API_KEY/);
  assert.match(command, /--data-raw '[^']+'$/);
});

test('OpenAPI references resolve locally', () => {
  function visit(node) {
    if (!node || typeof node !== 'object') return;
    if (node.$ref) {
      assert.ok(node.$ref.startsWith('#/'));
      assert.ok(node.$ref.slice(2).split('/').reduce((obj, key) => obj[key], spec));
    }
    Object.values(node).forEach(visit);
  }
  visit(spec);
});

test('live checks always require an operator-issued token; the mock never takes one', () => {
  assert.deepEqual(operation.security, [{ bearerAuth: [] }]);
  assert.equal(spec.components.securitySchemes.bearerAuth.scheme, 'bearer');
  assert.doesNotMatch(html, /anonymous|\/admin\//i);
  assert.match(html, /<!--API_LIMITS-->/);
  assert.match(operation.description, /batch-only/i);
});
