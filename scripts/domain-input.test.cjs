const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

// Run the actual browser helpers with startup disabled, without a DOM library
// or a network request. Only the initial element bindings need DOM stubs.
const source = fs.readFileSync(path.join(__dirname, '../static/app.js'), 'utf8');
const startup = '  init();\n})();';
assert.equal(source.split(startup).length, 2, 'expected one browser startup entry');
const elements = new Map();
elements.set('#searchForm', {dataset: {maxTlds: '100'}});
const context = {
  document: {
    querySelector(selector) {
      if (!elements.has(selector)) elements.set(selector, { querySelector: () => ({}) });
      return elements.get(selector);
    },
    querySelectorAll: () => [],
  },
};
vm.runInNewContext(source.replace(startup, `  globalThis.domainInput = {
    parseSearchInput, isValidLabel, isValidTld, validateSearch, getTlds
  };\n})();`), context);
const { parseSearchInput, isValidLabel, isValidTld, validateSearch, getTlds } = context.domainInput;
const plain = value => JSON.parse(JSON.stringify(value));

test('parses compound domains without dropping part of the suffix', () => {
  assert.deepEqual(plain(parseSearchInput('Example.CO.UK')), {
    keyword: 'Example', parts: ['Example'], suffix: 'co.uk',
  });
  assert.deepEqual(plain(parseSearchInput('my project.com.au')), {
    keyword: 'myproject', parts: ['my', 'project'], suffix: 'com.au',
  });
});

test('keeps ordinary keyword and single suffix behavior', () => {
  assert.deepEqual(plain(parseSearchInput('my project')), {
    keyword: 'myproject', parts: ['my', 'project'], suffix: '',
  });
  assert.deepEqual(plain(parseSearchInput('example.com')), {
    keyword: 'example', parts: ['example'], suffix: 'com',
  });
  assert.equal(validateSearch('example', ['com', 'co.uk', 'com.au']), null);
});

test('normalizes and deduplicates custom compound suffixes', () => {
  elements.get('#tldTextarea').value = '.CO.UK\ncom.au\nco.uk\ncom';
  assert.deepEqual(plain(getTlds()), ['co.uk', 'com.au', 'com']);
});

test('rejects malformed and unsupported non-ASCII input before lookup', () => {
  for (const raw of ['example.co..uk', 'example.co-.uk', '.example.com', 'example.com.', 'https://example.co.uk', '例子.com']) {
    const parsed = parseSearchInput(raw);
    assert.ok(validateSearch(parsed.keyword, ['com']), `${raw} should fail validation`);
  }
  for (const suffix of ['co..uk', '.co.uk', 'co-.uk', 'co.uk/path', 'a'.repeat(64) + '.uk']) {
    assert.equal(isValidTld(suffix), false, suffix);
    assert.ok(validateSearch('example', [suffix]), suffix);
  }
  assert.equal(isValidLabel('a'.repeat(64)), false);
});

test('checks total domain length as well as every label', () => {
  const suffix253 = 'a'.repeat(63) + '.' + 'b'.repeat(63) + '.' + 'c'.repeat(61);
  const suffix254 = 'a'.repeat(63) + '.' + 'b'.repeat(63) + '.' + 'c'.repeat(62);
  assert.equal(validateSearch('x'.repeat(63), [suffix253]), null);
  assert.ok(validateSearch('x'.repeat(63), [suffix254]));
  assert.ok(validateSearch(parseSearchInput('x'.repeat(63) + '.' + suffix254).keyword, ['com']));
});
