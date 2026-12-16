'use strict';

const exampleErrors = {
  400: ['invalid_request'],
  401: ['unauthorized', 'WWW-Authenticate: Bearer'],
  405: ['method_not_allowed', 'Allow: POST'],
  413: ['payload_too_large'],
  415: ['unsupported_media_type'],
  429: ['rate_limited', 'Retry-After: 2'],
  503: ['busy', 'Retry-After: 5'],
};

function mockResult(name, index, timeout) {
  const input = name.trim().replace(/\.$/, '');
  const labels = input.split('.');
  const validLabel = /^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$/;
  if (input.length > 253 || labels.length < 2 || !labels.every(label => validLabel.test(label))) {
    return { index, domain: input, status: 'unknown', error: 'invalid_domain' };
  }
  const domain = input.toLowerCase();
  const suffix = domain.slice(domain.indexOf('.') + 1);
  if (!['com', 'net', 'io', 'co.uk'].includes(suffix)) {
    return { index, domain, status: 'unknown', error: 'unsupported_suffix' };
  }
  if (timeout) return { index, domain, status: 'unknown', error: 'timeout' };

  // Use deterministic fixtures so duplicates match without doing any lookups.
  const status = { com: 'registered', net: 'available', io: 'reserved', 'co.uk': 'available' }[suffix];
  return { index, domain, status, checked_at: '2026-01-15T12:00:00Z' };
}

function commandBody(input) {
  const domains = input.split('\n').map(line => line.trim()).filter(Boolean);
  // Single-quoted shell argument. Escape apostrophes and non-ASCII characters
  // as JSON Unicode sequences to keep the copied command printable and literal.
  return JSON.stringify({ domains }).replace(/'|[^\x20-\x7e]/g, char =>
    '\\u' + char.charCodeAt(0).toString(16).padStart(4, '0'));
}

function curlCommand(body) {
  return [
    "printf 'Authorization: Bearer %s\\n' \"$DMCHECK_API_KEY\" |",
    '  curl "$DMCHECK_BASE_URL/api/v1/check" -H @-',
    "  -H 'Content-Type: application/json'",
    "  --data-raw '" + body + "'",
  ].join(' \\\n');
}

function simulate(body, scenario) {
  const { domains } = JSON.parse(body);
  let status = Number(scenario);
  if (!exampleErrors[status]) {
    if (body.length > 8192) status = 413;
    else if (!domains.length || domains.length > 20) status = 400;
    else {
      const results = domains.map((domain, i) => mockResult(domain, i, scenario === 'timeout'));
      return { status: 200, body: { results } };
    }
  }
  const [error, header] = exampleErrors[status];
  return { status, header, body: { error } };
}

// Color JSON strings without ever parsing user input as HTML.
function renderJSON(target, body) {
  const tokens = JSON.stringify(body, null, 2).split(/("(?:[^"\\]|\\.)*":?)/g);
  target.replaceChildren(...tokens.map(token => {
    if (!token.startsWith('"')) return token;
    const span = document.createElement('span');
    span.className = token.endsWith(':') ? 'json-key' : 'json-value';
    span.textContent = token;
    return span;
  }));
  target.scrollTop = 0;
}

function initPlayground() {
  const byId = id => document.getElementById(id);
  const theme = byId('themeToggle');
  const root = document.documentElement;
  theme.setAttribute('aria-pressed', root.dataset.theme === 'carbon');
  theme.addEventListener('click', () => {
    const dark = root.dataset.theme !== 'carbon';
    if (dark) root.dataset.theme = 'carbon';
    else delete root.dataset.theme;
    theme.setAttribute('aria-pressed', dark);
    try { localStorage.setItem('dq_theme', dark ? 'carbon' : 'graphite'); } catch {}
  });

  const domains = byId('domains');
  const scenario = byId('scenario');
  const status = byId('status');
  const header = byId('responseHeader');
  const response = byId('response');
  const command = byId('command');
  const copy = byId('copyCommand');
  const copyLabel = copy.querySelector('span');
  let copyTimer;

  function updateCommand() {
    command.textContent = curlCommand(commandBody(domains.value));
    copyLabel.textContent = 'Copy cURL';
  }

  function run() {
    const result = simulate(commandBody(domains.value), scenario.value);
    status.textContent = 'HTTP ' + result.status;
    status.toggleAttribute('data-error', result.status !== 200);
    header.hidden = !result.header;
    header.textContent = result.header || '';
    renderJSON(response, result.body);
  }

  domains.addEventListener('input', () => {
    updateCommand();
    status.textContent = '';
    header.hidden = true;
    response.textContent = 'Run the simulation to update the response.';
  });
  domains.addEventListener('keydown', event => {
    if ((event.ctrlKey || event.metaKey) && event.key === 'Enter' && !event.isComposing) {
      event.preventDefault();
      run();
    }
  });
  scenario.addEventListener('change', run);
  byId('simulate').addEventListener('click', run);
  byId('reset').addEventListener('click', () => {
    domains.value = domains.defaultValue;
    scenario.value = '';
    updateCommand();
    run();
  });
  copy.addEventListener('click', async () => {
    clearTimeout(copyTimer);
    try {
      await navigator.clipboard.writeText(command.textContent);
      copyLabel.textContent = 'Copied';
    } catch {
      const selection = window.getSelection();
      selection.selectAllChildren(command);
      copyLabel.textContent = 'Selected · copy manually';
    }
    copyTimer = setTimeout(() => { copyLabel.textContent = 'Copy cURL'; }, 2500);
  });
  updateCommand();
  run();
}

if (typeof document !== 'undefined') {
  try {
    if (['carbon', 'dark'].includes(localStorage.getItem('dq_theme'))) {
      document.documentElement.dataset.theme = 'carbon';
    }
  } catch {}
  document.addEventListener('DOMContentLoaded', initPlayground);
}
if (typeof module !== 'undefined') module.exports = { commandBody, curlCommand, simulate };
