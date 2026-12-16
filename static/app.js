(function () {
  'use strict';

  const DEFAULT_TLDS = ['com','ai','io','org','net','app','dev','im','pro','one','co','me','xyz','tv','us'];
  const LS_KEY = 'dq_custom_tlds';
  const LS_THEME = 'dq_theme';
  const LS_INSTANT = 'dq_instant';
  const SUPPORTED_LANGS = ['en', 'zh', 'ja', 'ko', 'es'];
  const THEME_CYCLE = ['graphite', 'carbon'];
  const THEME_ICONS = {
    graphite: '<path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/>',
    carbon: '<circle cx="12" cy="12" r="5"/><line x1="12" y1="1" x2="12" y2="3"/><line x1="12" y1="21" x2="12" y2="23"/><line x1="4.22" y1="4.22" x2="5.64" y2="5.64"/><line x1="18.36" y1="18.36" x2="19.78" y2="19.78"/><line x1="1" y1="12" x2="3" y2="12"/><line x1="21" y1="12" x2="23" y2="12"/><line x1="4.22" y1="19.78" x2="5.64" y2="18.36"/><line x1="18.36" y1="5.64" x2="19.78" y2="4.22"/>'
  };
  const DOMAIN_LABEL_RE = /^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$/;

  const $ = s => document.querySelector(s);

  const app = $('#app');
  const form = $('#searchForm');
  const maxSearchTlds = Number(form.dataset.maxTlds);
  const searchLabel = $('#searchBtn .btn-text');
  const input = $('#keyword');
  const queryPreview = $('#queryPreview');
  const tldToggle = $('#tldToggle');
  const tldAction = $('#tldAction');
  const tldSummary = $('#tldSummary');
  const tldEditor = $('#tldEditor');
  const tldTextarea = $('#tldTextarea');
  const resultsSection = $('#resultsSection');
  const statsLine = $('#statsLine');
  const resultsList = $('#resultsList');
  const ledgerTitle = $('#ledgerTitle');
  const progressText = $('#progressText');
  const progressCount = $('#progressCount');
  const progressTrack = $('#progressTrack');
  const progressFill = $('#progressFill');
  const snapshotButton = $('#snapshotButton');
  const snapshotOverlay = $('#snapshotOverlay');
  const snapshotDialog = $('#snapshotDialog');
  const snapshotPreview = $('#snapshotPreview');
  const snapshotClose = $('#snapshotClose');
  const snapshotCopy = $('#snapshotCopy');
  const snapshotDownload = $('#snapshotDownload');
  const snapshotShare = $('#snapshotShare');
  const snapshotStatus = $('#snapshotStatus');
  const errorSection = $('#errorSection');
  const errorMsg = $('#errorMsg');
  const formError = $('#formError');
  const panel = $('#detailPanel');
  const panelTitle = $('#panelTitle');
  const panelSubtitle = $('#panelSubtitle');
  const panelBody = $('#panelBody');
  const panelOverlay = $('#panelOverlay');
  const panelClose = $('#panelClose');
  const langSwitch = $('#langSwitch');
  const clearBtn = $('#clearBtn');
  const themeToggle = $('#themeToggle');
  const lineCount = $('#lineCount');
  const uniqueCount = $('#uniqueCount');
  const invalidCount = $('#invalidCount');
  const instantSettings = $('#instantSettings');
  const instantToggle = $('#instantToggle');
  const instantInfo = $('#instantInfo');
  const instantNotice = $('#instantNotice');
  const instantMode = instantSettings?.dataset?.mode || 'off';
  const recentResults = new Map();
  const instantTlds = new Set((instantSettings?.dataset?.tlds || '').split(',').filter(isValidTld));
  let instantJob = null;
  let instantTimer = null;
  let pauseUntil = 0;
  let composing = false;

  let currentSearch = null;
  let activeRow = null;
  let panelRestoreTarget = null;
  let panelRequest = null;
  let activeSnapshotBlob = null;
  let activeSnapshotFileName = '';
  let activeSnapshotUrl = '';
  let snapshotReturnFocus = null;

  let currentLang = 'en';
  let currentTheme = 'graphite';
  let translations = {};

  function T(key) {
    return translations[key] || key;
  }

  function detectLang() {
    const seg = location.pathname.split('/')[1];
    if (SUPPORTED_LANGS.includes(seg) && seg !== 'en') return seg;
    return 'en';
  }

  async function loadTranslations(lang) {
    if (lang === 'en') {
      try {
        const res = await fetch('/lang/en.json?v=37');
        if (res.ok) translations = await res.json();
      } catch (_) {}
      return;
    }
    try {
      const res = await fetch('/lang/' + lang + '.json?v=37');
      if (res.ok) translations = await res.json();
    } catch (_) {}
  }

  function applyTranslations() {
    document.querySelectorAll('[data-i18n]').forEach(el => {
      const key = el.getAttribute('data-i18n');
      if (translations[key]) {
        if (el.tagName === 'TITLE') {
          document.title = translations[key];
        } else {
          el.textContent = translations[key];
        }
      }
    });
    document.querySelectorAll('[data-i18n-placeholder]').forEach(el => {
      const key = el.getAttribute('data-i18n-placeholder');
      if (translations[key]) el.placeholder = translations[key];
    });
    document.querySelectorAll('[data-i18n-html]').forEach(el => {
      const key = el.getAttribute('data-i18n-html');
      if (translations[key]) el.innerHTML = translations[key];
    });
    document.querySelectorAll('[data-i18n-aria-label]').forEach(el => {
      const key = el.getAttribute('data-i18n-aria-label');
      if (translations[key]) el.setAttribute('aria-label', translations[key]);
    });
    const htmlLangs = { en: 'en', zh: 'zh-CN', ja: 'ja', ko: 'ko', es: 'es' };
    document.documentElement.lang = htmlLangs[currentLang] || 'en';
  }

  const STATUS_KEY_MAP = {
    'clientdeleteprohibited': 'statusClientDeleteProhibited',
    'clienttransferprohibited': 'statusClientTransferProhibited',
    'clientupdateprohibited': 'statusClientUpdateProhibited',
    'clienthold': 'statusClientHold',
    'clientrenewprohibited': 'statusClientRenewProhibited',
    'serverdeleteprohibited': 'statusServerDeleteProhibited',
    'servertransferprohibited': 'statusServerTransferProhibited',
    'serverupdateprohibited': 'statusServerUpdateProhibited',
    'serverhold': 'statusServerHold',
    'serverrenewprohibited': 'statusServerRenewProhibited',
    'addperiod': 'statusAddPeriod',
    'autorenewperiod': 'statusAutoRenewPeriod',
    'redemptionperiod': 'statusRedemptionPeriod',
    'pendingdelete': 'statusPendingDelete',
    'pendingtransfer': 'statusPendingTransfer',
    'ok': 'statusOk',
    'active': 'statusActive',
  };

  function initTheme() {
    const saved = localStorage.getItem(LS_THEME);
    if (saved === 'dark') {
      currentTheme = 'carbon';
    } else if (saved === 'light' || saved === 'auto') {
      currentTheme = 'graphite';
    } else {
      currentTheme = THEME_CYCLE.includes(saved) ? saved : 'graphite';
    }
    applyTheme();
  }

  function applyTheme() {
    if (currentTheme === 'carbon') {
      document.documentElement.setAttribute('data-theme', currentTheme);
    } else {
      document.documentElement.removeAttribute('data-theme');
    }
    updateThemeIcon();
  }

  function cycleTheme() {
    const idx = THEME_CYCLE.indexOf(currentTheme);
    currentTheme = THEME_CYCLE[(idx + 1) % THEME_CYCLE.length];
    localStorage.setItem(LS_THEME, currentTheme);
    applyTheme();
  }

  function updateThemeIcon() {
    const svg = themeToggle.querySelector('.theme-icon');
    if (svg) svg.innerHTML = THEME_ICONS[currentTheme] || THEME_ICONS.graphite;
    themeToggle.setAttribute('aria-label', currentTheme === 'carbon' ? T('themeDayLabel') : T('themeNightLabel'));
  }

  async function init() {
    initTheme();

    currentLang = detectLang();
    await loadTranslations(currentLang);
    applyTranslations();
    updateThemeIcon();

    langSwitch.value = currentLang;
    langSwitch.addEventListener('change', () => {
      const lang = langSwitch.value;
      location.href = lang === 'en' ? '/' : '/' + lang + '/';
    });

    themeToggle.addEventListener('click', cycleTheme);
    if (snapshotButton) {
      snapshotButton.addEventListener('click', createResultSnapshot);
    }
    if (snapshotClose) snapshotClose.addEventListener('click', closeSnapshotDialog);
    if (snapshotOverlay) snapshotOverlay.addEventListener('click', closeSnapshotDialog);
    if (snapshotCopy) snapshotCopy.addEventListener('click', copyActiveSnapshot);
    if (snapshotDownload) snapshotDownload.addEventListener('click', downloadActiveSnapshot);
    if (snapshotShare) snapshotShare.addEventListener('click', shareActiveSnapshot);

    loadTldSettings();
    if (instantMode !== 'off' && instantTlds.size && typeof ReadableStream !== 'undefined' && typeof TextDecoder !== 'undefined') {
      instantSettings.hidden = false;
      instantNotice.textContent = T(instantMode === 'live' ? 'instantNotice' : 'instantDescription');
      // Keep the registry disclosure visible before the visitor opts in.
      instantInfo.hidden = instantMode === 'live';
      instantNotice.hidden = !instantInfo.hidden;
      if (!instantInfo.hidden) {
        instantInfo.addEventListener('click', () => {
          instantNotice.hidden = !instantNotice.hidden;
          instantInfo.setAttribute('aria-expanded', String(!instantNotice.hidden));
        });
      }
      // Consent to checking this page or this server does not include upstream lookups.
      instantToggle.checked = localStorage.getItem(LS_INSTANT) === instantMode;
      instantToggle.addEventListener('change', () => {
        if (instantToggle.checked) localStorage.setItem(LS_INSTANT, instantMode);
        else {
          localStorage.removeItem(LS_INSTANT);
          recentResults.clear();
        }
        scheduleInstant();
      });
      document.addEventListener('visibilitychange', () => { if (document.hidden) stopInstant(); });
      window.addEventListener('pagehide', () => {
        recentResults.clear();
        stopInstant();
      });
    }
    form.addEventListener('submit', e => { e.preventDefault(); if (!composing) doSearch(); });
    tldToggle.addEventListener('click', toggleTldEditor);
    $('#tldReset').addEventListener('click', resetTlds);
    tldTextarea.addEventListener('input', () => {
      stopInstant();
      saveTlds();
      updateTldUi();
      clearFormError();
    });
    panelClose.addEventListener('click', () => closePanel(true));
    panelOverlay.addEventListener('click', closePanel);
    $('#retrySearch').addEventListener('click', () => requestMissing(currentSearch));
    input.addEventListener('input', event => {
      if (clearBtn) clearBtn.hidden = !input.value;
      clearFormError();
      if (event.isComposing || composing) return stopInstant();
      updateQueryPreview();
      scheduleInstant();
    });
    input.addEventListener('compositionstart', () => { composing = true; stopInstant(); });
    input.addEventListener('compositionend', () => {
      composing = false;
      updateQueryPreview();
      scheduleInstant();
    });
    updateQueryPreview();
    if (clearBtn) {
      clearBtn.addEventListener('click', () => {
        input.value = '';
        stopInstant();
        clearBtn.hidden = true;
        clearFormError();
        updateQueryPreview();
        input.focus();
      });
    }
    document.addEventListener('keydown', e => {
      if (e.key === 'Escape' && snapshotDialog && snapshotDialog.classList.contains('open')) {
        closeSnapshotDialog();
        return;
      }
      if (e.key === 'Escape' && panel.classList.contains('open')) closePanel();
      else if (e.key === 'Escape' && !composing) {
        if (!tldEditor.hidden) {
          setTldEditorOpen(false);
          tldToggle.focus();
        } else if (!instantSettings.hidden && !instantInfo.hidden && !instantNotice.hidden) {
          instantNotice.hidden = true;
          instantInfo.setAttribute('aria-expanded', 'false');
        } else stopInstant();
      }
    });
  }

  function autoResize(el) {
    el.style.height = 'auto';
    el.style.height = el.scrollHeight + 'px';
  }

  function loadTldSettings() {
    const saved = localStorage.getItem(LS_KEY);
    if (saved !== null && saved.trim() !== '') {
      tldTextarea.value = saved;
    } else {
      tldTextarea.value = DEFAULT_TLDS.join('\n');
    }
    autoResize(tldTextarea);
    updateTldUi();
  }

  function saveTlds() {
    const val = tldTextarea.value.trim();
    if (val === '' || val === DEFAULT_TLDS.join('\n')) {
      localStorage.removeItem(LS_KEY);
    } else {
      localStorage.setItem(LS_KEY, tldTextarea.value);
    }
    autoResize(tldTextarea);
  }

  function resetTlds() {
    stopInstant();
    tldTextarea.value = DEFAULT_TLDS.join('\n');
    localStorage.removeItem(LS_KEY);
    autoResize(tldTextarea);
    updateTldUi();
  }

  function getTlds() {
    const lines = tldTextarea.value.split(/[\n,]+/).map(s => s.trim().replace(/^\./, '').toLowerCase()).filter(Boolean);
    return lines.length > 0 ? [...new Set(lines)] : DEFAULT_TLDS;
  }

  function toggleTldEditor(event) {
    setTldEditorOpen(tldEditor.hidden);
    if (!tldEditor.hidden && event.detail === 0) tldTextarea.focus();
  }

  function setTldEditorOpen(open) {
    tldEditor.hidden = !open;
    tldEditor.classList.toggle('open', open);
    tldToggle.setAttribute('aria-expanded', String(open));
    tldAction.textContent = T(open ? 'tldToggleHide' : 'tldToggle');
    if (open) {
      autoResize(tldTextarea);
      tldEditor.style.maxHeight = tldEditor.scrollHeight + 'px';
    } else {
      tldEditor.style.maxHeight = '0px';
    }
  }

  function getTldStats() {
    const rawLines = tldTextarea.value.split(/\n/).map(s => s.trim()).filter(Boolean);
    const unique = getTlds();
    const invalid = unique.filter(tld => !isValidTld(tld)).length;
    return { rawLines, unique, invalid };
  }

  function updateTldUi() {
    const stats = getTldStats();
    const tlds = stats.unique.length ? stats.unique : DEFAULT_TLDS;
    if (lineCount) lineCount.textContent = String(stats.rawLines.length || DEFAULT_TLDS.length);
    if (uniqueCount) uniqueCount.textContent = String(tlds.length);
    if (invalidCount) invalidCount.textContent = String(stats.invalid);
    tldSummary.textContent = '(' + tlds.length + ')';
    tldToggle.title = T(tlds.length === 1 ? 'oneTld' : 'selectedTlds').replace('{n}', tlds.length);
    if (!tldEditor.hidden) {
      autoResize(tldTextarea);
      tldEditor.style.maxHeight = tldEditor.scrollHeight + 'px';
    }
  }

  function isValidLabel(s) {
    return s.length > 0 && s.length <= 63 && DOMAIN_LABEL_RE.test(s);
  }

  function isValidTld(s) {
    return s.length > 0 && s.length <= 251 && s.split('.').every(isValidLabel);
  }

  function parseSearchInput(raw) {
    const compact = raw.replace(/\s+/g, '');
    // The keyword is one label; keep compound suffixes such as co.uk intact.
    const dot = compact.indexOf('.');
    const suffix = compact.slice(dot + 1);
    const hasSuffix = dot > 0 && compact.length <= 253 && isValidTld(suffix);
    const label = hasSuffix ? raw.slice(0, raw.indexOf('.')) : raw;
    return {
      keyword: hasSuffix ? compact.slice(0, dot) : compact,
      parts: label.trim().split(/\s+/),
      suffix: hasSuffix ? suffix.toLowerCase() : ''
    };
  }

  function updateQueryPreview() {
    const { keyword, parts, suffix } = parseSearchInput(input.value);

    queryPreview.replaceChildren();
    queryPreview.hidden = !isValidLabel(keyword) || (parts.length === 1 && !suffix);
    if (queryPreview.hidden) return;

    parts.forEach((part, index) => {
      if (index > 0) queryPreview.append(' + ');
      const chip = document.createElement('span');
      chip.className = 'query-preview-chip';
      chip.textContent = part;
      queryPreview.append(chip);
    });

    if (suffix) {
      const extension = document.createElement('span');
      extension.className = 'query-preview-chip query-preview-suffix';
      extension.textContent = '.' + suffix;
      queryPreview.append(' ', extension);
    }
  }

  function validateSearch(keyword, tlds, count = tlds.length) {
    if (!keyword) {
      return { message: T('errorEmptyKeyword'), target: input };
    }

    if (!isValidLabel(keyword)) {
      return { message: T('errorInvalidKeyword'), target: input };
    }

    if (count > maxSearchTlds) {
      return { message: T('errorTldLimit').replace('{max}', maxSearchTlds), target: tldTextarea };
    }

    for (var i = 0; i < tlds.length; i++) {
      if (!isValidTld(tlds[i]) || keyword.length + 1 + tlds[i].length > 253) {
        return { message: T('errorInvalidTld').replace('{tld}', tlds[i]), target: tldTextarea };
      }
    }

    return null;
  }

  function showFormError(msg, target) {
    formError.textContent = msg;
    formError.hidden = false;
    input.setAttribute('aria-invalid', target === input ? 'true' : 'false');
    tldTextarea.setAttribute('aria-invalid', target === tldTextarea ? 'true' : 'false');
    if (target === tldTextarea && tldEditor.hidden) {
      setTldEditorOpen(true);
    }
    target.focus();
  }

  function clearFormError() {
    formError.textContent = '';
    formError.hidden = true;
    input.removeAttribute('aria-invalid');
    tldTextarea.removeAttribute('aria-invalid');
  }

  // Only the currently visible preview may paint the ledger. A submitted
  // search owns its rows even when detached, so its stream can finish safely.
  function previewVisible() {
    return !!instantJob?.rows.size;
  }

  function updateLedgerTitle() {
    if (!currentSearch || previewVisible()) return;
    const {keyword, suffix} = parseSearchInput(input.value);
    const previous = keyword.toLowerCase() !== currentSearch.keyword.toLowerCase() || suffix !== currentSearch.suffix;
    ledgerTitle.hidden = !previous;
    ledgerTitle.textContent = previous
      ? T('instantPrevious').replace('{name}', currentSearch.keyword)
      : currentSearch.keyword;
  }

  function stopInstant() {
    clearTimeout(instantTimer);
    const visible = previewVisible();
    instantJob?.controller.abort();
    instantJob = null;
    updateLedgerTitle();
    if (!visible) return;
    searchLabel.textContent = T('searchBtn');
    resultsList.replaceChildren();
    resultsSection.hidden = !currentSearch;
    if (!currentSearch) return;
    for (const row of currentSearch.rows.values()) resultsList.appendChild(row);
    if (currentSearch.complete) sortRows();
    errorSection.hidden = !!currentSearch.run || currentSearch.complete;
    updateStats();
  }

  // No persistent history. Keep only status/date for recent exact matches.
  function rememberResult(result) {
    if (!instantToggle.checked || result.status === 'unknown') return;
    const {domain, status, registered, checked_at} = result;
    recentResults.delete(domain);
    recentResults.set(domain, {domain, status, registered, checked_at, source: 'cache', at: Date.now()});
    if (recentResults.size > 64) recentResults.delete(recentResults.keys().next().value);
  }

  function showPreviewRow(job, result) {
    if (job !== instantJob || result.status === 'unknown') return;
    if (!job.rows.size) {
      if (activeRow) closePanel(false);
      resultsList.replaceChildren();
      resultsSection.hidden = false;
      errorSection.hidden = true;
      ledgerTitle.hidden = true;
      ledgerTitle.textContent = job.keyword;
      snapshotButton.hidden = snapshotButton.disabled = true;
      progressTrack.hidden = progressCount.hidden = statsLine.hidden = true;
      progressText.hidden = false;
      if (job.total > 1) searchLabel.textContent = T('searchAll');
    }
    const row = buildRow(result, document.createElement('div'), true);
    job.rows.set(result.domain, row);
    // Network responses can arrive out of order. Keep the user's suffix order.
    for (const domain of job.domains) {
      if (job.rows.has(domain)) resultsList.appendChild(job.rows.get(domain));
    }
    const cached = Array.from(job.rows.keys()).every(name => job.results.get(name).source === 'cache');
    progressText.textContent = T(cached ? 'instantCached' : 'instantPreviewLabel');
  }

  function scheduleInstant() {
    if (!instantTlds.size || instantSettings.hidden) return updateLedgerTitle();
    stopInstant();
    if (!instantToggle.checked || document.hidden || composing) return;
    const {keyword, suffix} = parseSearchInput(input.value);
    if (keyword.length < 3 || !isValidLabel(keyword)) return;
    const selected = getTlds();
    const total = selected.length + (suffix && !selected.includes(suffix) ? 1 : 0);
    if (validateSearch(keyword, selected, total)) return;
    const tlds = (suffix ? [suffix] : selected.slice(0, 3)).filter(tld => instantTlds.has(tld));
    if (!tlds.length) return;
    instantTimer = setTimeout(() => {
      const job = {
        keyword: keyword.toLowerCase(), suffix, total, tlds: [], rows: new Map(), results: new Map(),
        domains: tlds.map(tld => keyword.toLowerCase() + '.' + tld),
        controller: new AbortController(), started: Date.now()
      };
      instantJob = job;
      for (const [index, domain] of job.domains.entries()) {
        const hit = recentResults.get(domain);
        if (!hit || job.started - hit.at > 10000) {
          job.tlds.push(tlds[index]);
          continue;
        }
        job.results.set(domain, hit);
        showPreviewRow(job, hit);
      }
      if (!job.tlds.length || instantMode === 'memory' || Date.now() < pauseUntil) {
        job.finished = true;
        return;
      }
      job.done = readInstant(job);
    }, 350);
  }

  function canPromote(result) {
    // A preview never includes registrar actions. Verify availability on
    // submission and let the server attach offers only to the full response.
    const age = Date.now() - Date.parse(result?.checked_at);
    return age >= 0 && age <= 10000 && (result.status === 'registered' || result.status === 'reserved');
  }

  async function readInstant(job) {
    const timer = setTimeout(() => job.controller.abort(), 3500);
    let cooldown = 5;
    try {
      const res = await fetch('/api/preview', {
        method: 'POST', headers: {'Content-Type': 'application/json'},
        body: JSON.stringify({keyword: job.keyword, tlds: job.tlds, live: instantMode === 'live'}),
        signal: job.controller.signal, cache: 'no-store'
      });
      if (!res.ok) {
        cooldown = Math.max(cooldown, Number(res.headers.get('Retry-After')) || 0);
        throw new Error();
      }
      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buffered = '';
      while (job.results.size < job.domains.length) {
        const {value, done} = await reader.read();
        if (job.controller.signal.aborted) return;
        if (done) break;
        const lines = (buffered + decoder.decode(value, {stream: true})).split('\n');
        buffered = lines.pop();
        for (const line of lines) {
          const result = JSON.parse(line);
          if ((!isResult(result) && result?.status !== 'skipped') || !job.domains.includes(result.domain) ||
              job.results.has(result.domain)) continue;
          job.results.set(result.domain, result);
          if (result.status === 'skipped') continue;
          if (job === instantJob) {
            rememberResult(result);
            showPreviewRow(job, result);
          } else if (canPromote(result)) {
            job.forward?.(result);
          }
        }
      }
    } catch {
      // A preview is optional. Back off silently and keep manual search available.
      if (job === instantJob) {
        pauseUntil = Math.max(pauseUntil, Date.now() + cooldown * 1000);
      }
    } finally {
      clearTimeout(timer);
      job.finished = true;
    }
  }

  function takeInstant(keyword, suffix) {
    const job = instantJob;
    if (!job || job.keyword !== keyword.toLowerCase() || job.suffix !== suffix ||
        Date.now() - job.started > 10000) {
      stopInstant();
      return null;
    }
    instantJob = null; // Transfer ownership without restoring the previous table.
    searchLabel.textContent = T('searchBtn');
    return job;
  }

  function doSearch() {
    const search = parseSearchInput(input.value);
    const { keyword: searchKeyword, suffix } = search;
    const tlds = getTlds();
    const ordered = suffix ? [suffix, ...tlds.filter(tld => tld !== suffix)] : tlds;
    const validation = validateSearch(searchKeyword, ordered);
    if (validation) {
      showFormError(validation.message, validation.target);
      return;
    }

    if (!tldEditor.hidden) setTldEditorOpen(false);
    clearFormError();

    if (currentSearch) {
      if (currentSearch.run && currentSearch.keyword === searchKeyword &&
          currentSearch.suffix === suffix && currentSearch.tlds.join() === ordered.join()) return stopInstant();
      currentSearch.run?.sources.forEach(source => source.close());
      currentSearch.run?.preview?.controller.abort();
      clearTimeout(currentSearch.retryTimer);
      clearTimeout(currentSearch.retryRequest?.timeout);
      currentSearch.retryRequest?.controller.abort();
      if (activeRow) closePanel(false);
    }

    const preview = takeInstant(searchKeyword, suffix);
    currentSearch = {
      ...search, tlds: ordered,
      pinnedDomain: suffix ? searchKeyword.toLowerCase() + '.' + suffix : '',
      rows: new Map(), results: new Map(), complete: false
    };
    ledgerTitle.hidden = true;
    ledgerTitle.textContent = searchKeyword;
    app.classList.remove('idle');
    resultsSection.hidden = false;
    requestMissing(currentSearch, preview);
  }

  function requestMissing(search, preview = null) {
    if (!search || search.run || search.complete) return;
    // A disconnect after the last row but before "done" needs a fresh batch.
    if (search.results.size === search.tlds.length) {
      if (activeRow) closePanel(false);
      search.results.clear();
    }
    if (!search.results.size) {
      search.rows.clear();
      if (!preview?.rows.size) resultsList.replaceChildren();
    }

    const run = {sources: new Set(), preview, interrupted: false};
    search.run = run;
    const isCurrent = () => search === currentSearch && search.run === run;
    const missing = [], pending = [], inFlight = [];
    const domainFor = tld => search.keyword.toLowerCase() + '.' + tld;
    for (const tld of search.tlds) {
      const domain = domainFor(tld);
      if (search.results.has(domain)) continue;
      if (!search.rows.has(domain)) {
        const row = preview?.rows.get(domain) || document.createElement('div');
        search.rows.set(domain, row);
        resultsList.appendChild(row);
      }
      const hit = preview?.results.get(domain);
      if (canPromote(hit)) {
        buildRow(hit, search.rows.get(domain));
        search.results.set(domain, hit);
        continue;
      }
      pending.push(domain);
      if (!hit && preview?.tlds.includes(tld) && !preview.finished) inFlight.push(tld);
      else missing.push(tld);
    }
    errorSection.hidden = true;
    updateStats();

    // Render the default list at once. Yield between chunks of long custom
    // lists, allowing a fast response to fill its own slot before a placeholder.
    function renderPending(start) {
      if (!isCurrent()) return;
      const end = Math.min(start + 32, pending.length);
      for (let i = start; i < end; i++) {
        const domain = pending[i];
        if (!search.results.has(domain)) buildRow({domain, status: 'pending'}, search.rows.get(domain));
      }
      if (end < pending.length) requestAnimationFrame(() => renderPending(end));
    }
    renderPending(0);

    function receive(result) {
      if (!isCurrent() || !isResult(result) || !search.rows.has(result.domain) || search.results.has(result.domain)) return;
      buildRow(result, search.rows.get(result.domain));
      search.results.set(result.domain, result);
      rememberResult(result);
      updateStats();
    }

    function finish() {
      if (!isCurrent() || run.preview || run.sources.size) return;
      search.run = null;
      search.complete = !run.interrupted && search.results.size === search.rows.size;
      if (search.complete) {
        sortRows();
        retryUnknowns(search);
      } else {
        for (const [domain, row] of search.rows) {
          if (!search.results.has(domain)) buildRow({ domain, status: 'interrupted' }, row);
        }
        errorSection.hidden = previewVisible();
        errorMsg.textContent = T(search.results.size ? 'errorInterrupted' : 'errorSearchFailed');
      }
      updateStats();
    }

    function stream(tlds) {
      if (!tlds.length) return;
      const params = new URLSearchParams({
        keyword: search.keyword, tlds: tlds.join(','), stream: 'true', mode: 'summary'
      });
      if (tlds.includes(search.suffix)) params.set('priority', search.suffix);
      const source = new EventSource('/api/search?' + params);
      run.sources.add(source);
      source.addEventListener('message', e => {
        if (!isCurrent() || !run.sources.has(source)) return;
        let result;
        try { result = JSON.parse(e.data); } catch { return; }
        receive(result);
      });
      function close(done) {
        if (!run.sources.delete(source)) return;
        source.close();
        if (!done) run.interrupted = true;
        finish();
      }
      source.addEventListener('done', () => close(true));
      source.addEventListener('error', () => close(false));
    }

    // Start the other suffixes immediately. Only an interrupted or inconclusive
    // preview needs another lookup after the user submits the form.
    stream(missing);
    if (inFlight.length) {
      preview.forward = receive;
      preview.done.then(() => {
        if (!isCurrent()) return;
        run.preview = null;
        stream(inFlight.filter(tld => !search.results.has(domainFor(tld))));
        finish();
      });
    } else {
      run.preview = null;
      finish();
    }
  }

  function isResult(result) {
    return result && ['available', 'registered', 'reserved', 'unknown'].includes(result.status);
  }

  function updateStats() {
    if (previewVisible()) return;
    const { results, rows, complete, run } = currentSearch;
    progressText.hidden = progressCount.hidden = complete;
    progressTrack.hidden = !run;
    statsLine.hidden = !complete;
    if (complete) {
      let available = 0, unknown = 0;
      results.forEach(r => {
        if (r.status === 'available') available++;
        if (r.status === 'unknown') unknown++;
      });
      statsLine.textContent = T('ledgerStatsComplete')
        .replace('{total}', rows.size).replace('{available}', available)
        + (unknown ? ' · ' + T('ledgerUnknown').replace('{unknown}', unknown) : '');
    } else {
      progressText.textContent = T(run ? 'progressStreaming' : 'progressInterrupted');
    }
    progressCount.textContent = results.size + '/' + rows.size;
    progressFill.style.transform = 'scaleX(' + (results.size / rows.size) + ')';
    updateSnapshotButton();
  }

  function updateSnapshotButton() {
    if (snapshotButton) snapshotButton.hidden = snapshotButton.disabled = previewVisible() || !currentSearch?.complete;
  }

  function isRecentDate(s) {
    if (!s) return false;
    var d = parseDate(s);
    if (!d) return false;
    var diff = Math.floor((new Date() - d) / 86400000);
    return diff >= 0 && diff <= 6;
  }

  function makeRowOpenable(row, domain, status) {
    row.classList.add('clickable');
    row.dataset.openable = 'true';
    row.setAttribute('role', 'button');
    row.setAttribute('tabindex', '0');
    row.setAttribute('aria-label', T('openDetailsLabel').replace('{domain}', domain) + ' · ' + status);
    row.onclick = () => openPanel(domain, row);
    row.onkeydown = e => {
      if (e.key === 'Enter' || e.key === ' ') {
        e.preventDefault();
        openPanel(domain, row);
      }
    };
  }

  function buildRow(r, row = document.createElement('div'), preview = false) {
    if (preview && r.status === 'available') r = {...r, status: 'unverified'};
    const recent = r.status === 'registered' && isRecentDate(r.registered);
    const tone = recent ? 'recent' : r.status;
    row.className = 'domain-row ' + tone;
    row.dataset.domain = r.domain;
    if (row === activeRow) row.classList.add('active');

    const domain = document.createElement('div');
    domain.className = 'domain-name';
    const domainText = document.createElement('span');
    domainText.textContent = r.domain;
    domain.appendChild(domainText);

    if (r.status === 'available') {
      const copyBtn = document.createElement('button');
      copyBtn.type = 'button';
      copyBtn.className = 'copy-chip';
      copyBtn.textContent = T('copyBtn');
      copyBtn.setAttribute('aria-label', T('copyDomainLabel').replace('{domain}', r.domain));
      copyBtn.addEventListener('click', e => {
        e.stopPropagation();
        copyDomain(r.domain, copyBtn);
      });
      domain.appendChild(copyBtn);
      if (row.dataset.openable) {
        // An unknown row may become available after its one follow-up.
        row.onclick = row.onkeydown = null;
        delete row.dataset.openable;
        row.removeAttribute('role');
        row.removeAttribute('tabindex');
        row.removeAttribute('aria-label');
        if (activeRow === row) panelRestoreTarget = copyBtn;
      }
    }

    const resultCell = document.createElement('div');
    resultCell.className = 'result-cell';
    if (r.status === 'available') {
      resultCell.appendChild(buildAvailableActions(r));
    } else {
      if (r.status === 'registered' && r.registered) {
        const date = document.createElement('span');
        date.className = 'registration-date';
        date.textContent = recent ? shortDate(r.registered) : formatDate(r.registered);
        date.title = T('labelRegistered');
        resultCell.appendChild(date);
      }
      const status = buildResultValue(r, recent);
      resultCell.appendChild(status);
      if (!preview && r.status !== 'pending' && r.status !== 'interrupted') {
        const date = r.status === 'registered' && r.registered ? ' ' + formatDate(r.registered) : '';
        makeRowOpenable(row, r.domain, status.textContent + date);
      }
    }

    row.replaceChildren(domain, resultCell);
    return row;
  }

  function buildAvailableActions(r) {
    const wrap = document.createElement('div');
    wrap.className = 'available-actions';
    wrap.appendChild(buildResultValue(r, false));

    const options = registrationOptions(r);
    const lowest = lowestRegistrationOption(r);
    const primary = lowest || options[0];
    if (lowest && lowest.registration_usd) {
      const price = document.createElement('span');
      price.className = 'price-chip';
      price.textContent = formatUSD(lowest.registration_usd) + T('pricePerYearShort');
      price.title = T('priceRegistrarTitle')
        .replace('{registrar}', lowest.registrar_name)
        .replace('{date}', lowest.updated_at || '');
      wrap.appendChild(price);
    }
    if (primary && primary.register_url) {
      const register = document.createElement('a');
      register.className = 'register-link';
      register.href = primary.register_url;
      register.target = '_blank';
      register.rel = optionRel(primary);
      register.textContent = T('registerBtn');
      register.setAttribute('aria-label', T('registerDomainLabel')
        .replace('{domain}', r.domain)
        .replace('{registrar}', primary.registrar_name));
      register.addEventListener('click', e => e.stopPropagation());
      wrap.appendChild(register);
    }
    if (options.length > 1) {
      const compare = document.createElement('button');
      compare.type = 'button';
      compare.className = 'compare-chip';
      compare.textContent = T('compareBtn');
      compare.setAttribute('aria-label', T('compareRegistrarsLabel').replace('{domain}', r.domain));
      compare.addEventListener('click', e => {
        e.stopPropagation();
        openPanel(r.domain, compare.closest('.domain-row') || compare, compare);
      });
      wrap.appendChild(compare);
    }
    return wrap;
  }

  function buildResultValue(r, recent) {
    const value = document.createElement('span');
    value.className = 'result-value ';
    if (r.status === 'pending' || r.status === 'interrupted') {
      value.className += r.status;
      value.textContent = T(r.status === 'pending' ? 'searchBtnLoading' : 'progressInterrupted');
    } else if (r.status === 'available') {
      value.className += 'available';
      value.textContent = T('tagAvailable');
    } else if (r.status === 'reserved') {
      value.className += 'reserved';
      value.textContent = T('tagReserved');
    } else if (r.status === 'unverified') {
      value.className += 'unknown';
      value.textContent = T('instantUnverified');
    } else if (r.status === 'unknown') {
      value.className += 'unknown';
      value.textContent = T('tagUnknown');
    } else {
      value.className += recent ? 'fresh' : 'registered';
      value.textContent = T('tagRegistered');
    }
    return value;
  }

  function sortRows() {
    if (previewVisible()) return;
    const focused = document.activeElement;
    sortedResults().forEach(r => resultsList.appendChild(currentSearch.rows.get(r.domain)));
    if (resultsList.contains(focused)) focused.focus({ preventScroll: true });
  }

  function sortedResults() {
    var pinned = [], available = [], recent = [], registered = [], reserved = [], unknown = [];
    currentSearch.results.forEach(function(r) {
      if (r.domain === currentSearch.pinnedDomain) pinned.push(r);
      else if (r.status === 'available') available.push(r);
      else if (r.status === 'registered' && isRecentDate(r.registered)) recent.push(r);
      else if (r.status === 'registered') registered.push(r);
      else if (r.status === 'reserved') reserved.push(r);
      else unknown.push(r);
    });
    return pinned.concat(available, recent, registered, reserved, unknown);
  }

  function requestDetails(domain) {
    const search = currentSearch;
    const controller = new AbortController();
    const result = fetch('/api/whois/' + encodeURIComponent(domain), { signal: controller.signal })
      .then(res => { if (!res.ok) throw new Error(); return res.json(); })
      .then(data => {
        if (!isResult(data) || data.domain !== domain) throw new Error();
        const previous = search.results.get(domain);
        if (search === currentSearch && !controller.signal.aborted && previous && data.status !== 'unknown' &&
            (previous.status !== data.status || (data.registered && data.registered !== previous.registered))) {
          // A live answer supersedes a cached status. Keep raw details out of the list.
          const {status, registered, registration_options} = data;
          const row = search.rows.get(domain);
          const summary = {domain, status, registered, registration_options};
          buildRow(summary, row);
          if (row === activeRow && status !== 'available') panelRestoreTarget = row;
          search.results.set(domain, summary);
          rememberResult(data);
          if (search.complete) sortRows();
          updateStats();
        }
        return data;
      });
    return { domain, controller, result };
  }

  function retryUnknowns(search) {
    // Leave capacity for a new search or a user opening details.
    const queue = sortedResults().filter(r => r.status === 'unknown' && !r.no_retry).slice(0, 3);
    function schedule() {
      if (search !== currentSearch || !queue.length) return;
      search.retryTimer = setTimeout(async () => {
        if (search !== currentSearch) return;
        const { domain } = queue.shift();
        if (panelRequest?.domain === domain || search.results.get(domain).status !== 'unknown') return schedule();
        const request = requestDetails(domain);
        search.retryRequest = request;
        request.timeout = setTimeout(() => request.controller.abort(), 5000);
        try {
          await request.result;
        } catch {
          // Keep the unknown row openable for a manual check.
        } finally {
          clearTimeout(request.timeout);
          search.retryRequest = null;
          schedule();
        }
      }, 600);
    }
    schedule();
  }

  function copyDomain(domain, btn) {
    navigator.clipboard.writeText(domain).then(() => {
      btn.textContent = T('copiedBtn');
      btn.classList.add('copied');
      setTimeout(() => {
        btn.textContent = T('copyBtn');
        btn.classList.remove('copied');
      }, 650);
    }).catch(() => {
      const ta = document.createElement('textarea');
      ta.value = domain;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      document.execCommand('copy');
      document.body.removeChild(ta);
      btn.textContent = T('copiedBtn');
      btn.classList.add('copied');
      setTimeout(() => {
        btn.textContent = T('copyBtn');
        btn.classList.remove('copied');
      }, 650);
    });
  }

  async function createResultSnapshot() {
    if (!snapshotButton || previewVisible() || !currentSearch?.complete) return;
    const search = currentSearch;
    snapshotButton.disabled = true;
    snapshotButton.textContent = T('snapshotWorking');
    try {
      const canvas = renderSnapshotCanvas();
      const blob = await canvasToBlob(canvas);
      if (!blob) throw new Error('snapshot failed');
      if (search === currentSearch) openSnapshotDialog(blob);
    } catch (_) {
      if (search === currentSearch) showSnapshotStatus(T('snapshotFailed'), true);
    }
    snapshotButton.textContent = T('snapshotBtn');
    updateSnapshotButton();
  }

  function openSnapshotDialog(blob) {
    if (!snapshotDialog || !snapshotPreview) return;
    cleanupSnapshotPreview();
    activeSnapshotBlob = blob;
    activeSnapshotFileName = snapshotFileName();
    activeSnapshotUrl = URL.createObjectURL(blob);
    snapshotReturnFocus = document.activeElement;
    const img = document.createElement('img');
    img.src = activeSnapshotUrl;
    img.alt = T('snapshotPreviewLabel');
    img.decoding = 'async';
    snapshotPreview.appendChild(img);
    if (snapshotStatus) snapshotStatus.textContent = '';
    updateSnapshotActions();
    snapshotDialog.hidden = false;
    snapshotDialog.classList.add('open');
    snapshotDialog.setAttribute('aria-hidden', 'false');
    snapshotDialog.inert = false;
    snapshotOverlay.hidden = false;
    requestAnimationFrame(() => snapshotOverlay.classList.add('open'));
    if (snapshotCopy) snapshotCopy.focus({ preventScroll: true });
  }

  function closeSnapshotDialog() {
    if (!snapshotDialog) return;
    snapshotDialog.classList.remove('open');
    snapshotDialog.setAttribute('aria-hidden', 'true');
    snapshotDialog.inert = true;
    if (snapshotOverlay) snapshotOverlay.classList.remove('open');
    setTimeout(() => {
      snapshotDialog.hidden = true;
      if (snapshotOverlay) snapshotOverlay.hidden = true;
      cleanupSnapshotPreview();
    }, 120);
    activeSnapshotBlob = null;
    activeSnapshotFileName = '';
    if (snapshotReturnFocus && document.body.contains(snapshotReturnFocus)) {
      snapshotReturnFocus.focus({ preventScroll: true });
    }
    snapshotReturnFocus = null;
  }

  function cleanupSnapshotPreview() {
    if (snapshotPreview) snapshotPreview.innerHTML = '';
    if (activeSnapshotUrl) {
      URL.revokeObjectURL(activeSnapshotUrl);
      activeSnapshotUrl = '';
    }
  }

  function updateSnapshotActions() {
    const hasBlob = Boolean(activeSnapshotBlob);
    if (snapshotCopy) snapshotCopy.disabled = !hasBlob || !canCopyImage();
    if (snapshotDownload) snapshotDownload.disabled = !hasBlob;
    if (snapshotShare) snapshotShare.disabled = !hasBlob || !canShareSnapshot(activeSnapshotBlob);
  }

  async function copyActiveSnapshot() {
    if (!activeSnapshotBlob) return;
    setSnapshotButtonWorking(snapshotCopy, T('snapshotWorking'));
    const copied = await copySnapshotBlob(activeSnapshotBlob);
    if (copied) {
      setSnapshotButtonDone(snapshotCopy, T('snapshotCopied'), T('snapshotCopyImage'));
      showSnapshotStatus(T('snapshotCopiedStatus'), false);
    } else {
      setSnapshotButtonDone(snapshotCopy, T('snapshotCopyFailed'), T('snapshotCopyImage'));
      showSnapshotStatus(T('snapshotCopyUnavailable'), true);
    }
  }

  function downloadActiveSnapshot() {
    if (!activeSnapshotBlob) return;
    downloadSnapshotBlob(activeSnapshotBlob);
    setSnapshotButtonDone(snapshotDownload, T('snapshotSaved'), T('snapshotDownload'));
    showSnapshotStatus(T('snapshotSavedStatus'), false);
  }

  async function shareActiveSnapshot() {
    if (!activeSnapshotBlob) return;
    const file = snapshotFile(activeSnapshotBlob);
    if (!navigator.share || !navigator.canShare || !navigator.canShare({ files: [file] })) {
      showSnapshotStatus(T('snapshotShareUnavailable'), true);
      return;
    }
    setSnapshotButtonWorking(snapshotShare, T('snapshotWorking'));
    try {
      await navigator.share({
        files: [file],
        title: T('snapshotTitle'),
        text: T('snapshotShareText')
      });
      setSnapshotButtonDone(snapshotShare, T('snapshotShared'), T('snapshotShare'));
      showSnapshotStatus(T('snapshotSharedStatus'), false);
    } catch (_) {
      snapshotShare.textContent = T('snapshotShare');
      showSnapshotStatus(T('snapshotShareCancelled'), true);
    }
  }

  function setSnapshotButtonWorking(button, label) {
    if (!button) return;
    button.disabled = true;
    button.textContent = label;
  }

  function setSnapshotButtonDone(button, label, resetLabel) {
    if (!button) return;
    button.textContent = label;
    setTimeout(() => {
      button.textContent = resetLabel;
      updateSnapshotActions();
    }, 900);
  }

  function showSnapshotStatus(message, isError) {
    if (!snapshotStatus) return;
    snapshotStatus.textContent = message || '';
    snapshotStatus.classList.toggle('error', Boolean(isError));
  }

  function renderSnapshotCanvas() {
    const rows = sortedResults();
    const stats = getSnapshotStats(rows);
    const visibleRows = rows.slice(0, 40);
    const hiddenRows = Math.max(0, rows.length - visibleRows.length);
    const width = 560;
    const pad = 28;
    const contentWidth = width - pad * 2;
    const canvas = document.createElement('canvas');
    const ctx = canvas.getContext('2d');
    const chipFont = '600 20px ' + sansFont();
    ctx.font = chipFont;
    const chips = snapshotQueryChips(ctx, currentSearch, contentWidth);
    const headerExtra = chips.length ? chips[chips.length - 1].y : 0;
    const headerH = 102 + headerExtra;
    const rowH = 38;
    const footerH = 50;
    const height = headerH + (visibleRows.length + (hiddenRows ? 1 : 0)) * rowH + footerH;
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    canvas.width = width * dpr;
    canvas.height = height * dpr;
    canvas.style.width = '100%';
    canvas.style.maxWidth = width + 'px';
    canvas.style.height = 'auto';
    const pal = snapshotPalette();
    ctx.scale(dpr, dpr);
    ctx.fillStyle = pal.bg;
    ctx.fillRect(0, 0, width, height);

    fillRoundRect(ctx, 12, 12, width - 24, height - 24, 8, pal.card);
    ctx.strokeStyle = pal.border;
    ctx.lineWidth = 1;
    strokeRoundRect(ctx, 12.5, 12.5, width - 25, height - 25, 8);

    if (chips.length) {
      ctx.font = chipFont;
      chips.forEach(chip => {
        const x = pad + chip.x;
        const y = 26 + chip.y;
        if (chip.plus) {
          ctx.fillStyle = pal.muted;
          ctx.fillText('+', x - 20, y + 23);
        }
        fillRoundRect(ctx, x, y, chip.width, 34, 5, pal.mutedSoft);
        ctx.strokeStyle = pal.border;
        strokeRoundRect(ctx, x + .5, y + .5, chip.width - 1, 33, 5);
        ctx.fillStyle = chip.isSuffix ? pal.queryAccent : pal.ink;
        drawFit(ctx, chip.text, x + 10, y + 23, chip.width - 20);
      });
    } else {
      ctx.fillStyle = pal.ink;
      ctx.font = '620 30px ' + sansFont();
      drawFit(ctx, currentSearch.keyword || 'dmcheck', pad, 54, contentWidth);
    }

    ctx.fillStyle = pal.muted;
    ctx.font = '460 13px ' + sansFont();
    drawFit(ctx, snapshotSummaryText(stats), pad, 82 + headerExtra, contentWidth);

    ctx.strokeStyle = pal.border;
    ctx.beginPath();
    ctx.moveTo(pad, headerH);
    ctx.lineTo(width - pad, headerH);
    ctx.stroke();

    let y = headerH;
    visibleRows.forEach((row, index) => {
      drawSnapshotRow(ctx, row, index, pad, y, width - pad * 2, rowH, pal);
      y += rowH;
    });
    if (hiddenRows) {
      ctx.fillStyle = pal.muted;
      ctx.font = '520 13px ' + sansFont();
      drawFit(ctx, T('snapshotMore').replace('{n}', hiddenRows), pad + 10, y + 24, width - pad * 2);
      y += rowH;
    }

    ctx.strokeStyle = pal.border;
    ctx.beginPath();
    ctx.moveTo(pad, height - 40);
    ctx.lineTo(width - pad, height - 40);
    ctx.stroke();

    ctx.fillStyle = pal.muted;
    ctx.font = '650 13px ' + sansFont();
    ctx.fillText('dmCheck.app', pad, height - 20);
    ctx.textAlign = 'right';
    ctx.font = '460 12px ' + sansFont();
    drawFit(ctx, T('snapshotGenerated').replace('{time}', snapshotTime()), width - pad, height - 20, contentWidth - 120);
    ctx.textAlign = 'left';
    return canvas;
  }

  function snapshotQueryChips(ctx, search, maxWidth) {
    if (search.parts.length < 2 && !search.suffix) return [];
    const labels = search.suffix ? [...search.parts, '.' + search.suffix] : search.parts;
    let x = 0;
    let y = 0;
    return labels.map((text, index) => {
      const isSuffix = index === search.parts.length;
      const plus = index > 0 && !isSuffix;
      const gap = plus ? 26 : index > 0 ? 8 : 0;
      const width = Math.min(Math.ceil(ctx.measureText(text).width) + 20, maxWidth - gap);
      if (x + gap + width > maxWidth) {
        x = 0;
        y += 42;
      }
      x += gap;
      const chip = { text, x, y, width, plus, isSuffix };
      x += width;
      return chip;
    });
  }

  function drawSnapshotRow(ctx, r, index, x, y, w, h, pal) {
    const tone = snapshotTone(r);
    if (index % 2 === 1) {
      ctx.fillStyle = pal.rowAlt;
      fillRoundRect(ctx, x - 8, y + 4, w + 16, h - 8, 5, pal.rowAlt);
    }

    fillRoundRect(ctx, x, y + (h - 6) / 2, 6, 6, 3, tone.color);

    const result = snapshotResultText(r);
    ctx.font = tone.plain ? '500 13px ' + monoFont() : '560 12px ' + sansFont();
    const resultW = Math.min(150, Math.ceil(ctx.measureText(result).width) + (tone.plain ? 0 : 20));
    const resultX = x + w - resultW;

    ctx.fillStyle = pal.ink;
    ctx.font = '500 15px ' + monoFont();
    drawFit(ctx, r.domain, x + 14, y + 24, w - resultW - 26);

    if (tone.plain) {
      ctx.textAlign = 'right';
      ctx.fillStyle = pal.ink;
      ctx.font = '500 13px ' + monoFont();
      ctx.fillText(result, x + w, y + 24);
      ctx.textAlign = 'left';
    } else {
      fillRoundRect(ctx, resultX, y + 7, resultW, 24, 12, tone.bg);
      ctx.strokeStyle = tone.border;
      strokeRoundRect(ctx, resultX + .5, y + 7.5, resultW - 1, 23, 12);
      ctx.textAlign = 'center';
      ctx.fillStyle = tone.color;
      ctx.font = '560 12px ' + sansFont();
      ctx.fillText(result, resultX + resultW / 2, y + 23);
      ctx.textAlign = 'left';
    }

    ctx.strokeStyle = pal.borderSoft;
    ctx.beginPath();
    ctx.moveTo(x, y + h - .5);
    ctx.lineTo(x + w, y + h - .5);
    ctx.stroke();
  }

  function snapshotResultText(r) {
    const recent = r.status === 'registered' && isRecentDate(r.registered);
    if (r.status === 'available') {
      const lowest = lowestRegistrationOption(r);
      return lowest && lowest.registration_usd ? formatUSD(lowest.registration_usd) + T('pricePerYearShort') : T('tagAvailable');
    }
    if (r.status === 'reserved') return T('tagReserved');
    if (r.status === 'unknown') return T('tagUnknown');
    if (recent) return shortDate(r.registered);
    return r.registered ? formatDate(r.registered) : T('tagRegistered');
  }

  function snapshotTone(r) {
    const pal = snapshotPalette();
    const recent = r.status === 'registered' && isRecentDate(r.registered);
    if (r.status === 'available') return { color: pal.green, bg: pal.greenSoft, border: pal.greenBorder };
    if (r.status === 'reserved') return { color: pal.reserved, bg: pal.reservedSoft, border: pal.reservedBorder };
    if (r.status === 'unknown') return { color: pal.muted, bg: pal.mutedSoft, border: pal.border };
    if (recent) return { color: pal.amber, bg: pal.amberSoft, border: pal.amberBorder };
    return { color: pal.ink, plain: true };
  }

  function getSnapshotStats(rows) {
    const stats = { total: rows.length, available: 0, registered: 0, reserved: 0, unknown: 0 };
    rows.forEach(r => {
      if (stats[r.status] !== undefined) stats[r.status]++;
    });
    return stats;
  }

  function snapshotSummaryText(stats) {
    const parts = [T('snapshotTotalCount').replace('{n}', stats.total)];
    if (stats.available > 0) parts.push(T('snapshotAvailableCount').replace('{n}', stats.available));
    if (stats.registered > 0) parts.push(T('snapshotRegisteredCount').replace('{n}', stats.registered));
    if (stats.reserved > 0) parts.push(T('snapshotReservedCount').replace('{n}', stats.reserved));
    if (stats.unknown > 0) parts.push(T('snapshotUnknownCount').replace('{n}', stats.unknown));
    return parts.join(T('snapshotSep'));
  }

  function snapshotPalette() {
    if (currentTheme === 'carbon') {
      return {
        bg: '#111719',
        card: '#1d2527',
        rowAlt: '#222b2e',
        ink: '#e9eff0',
        muted: '#a9b4b8',
        brand: '#7f8b90',
        queryAccent: '#89e1d8',
        border: '#455256',
        borderSoft: '#303b3f',
        green: '#89e6aa',
        greenSoft: '#20372b',
        greenBorder: '#44765a',
        amber: '#e6ba5d',
        amberSoft: '#3a301d',
        amberBorder: '#79602b',
        reserved: '#e09271',
        reservedSoft: '#3c2b24',
        reservedBorder: '#7b5443',
        mutedSoft: '#283134'
      };
    }
    return {
      bg: '#f3f5f5',
      card: '#fbfcfc',
      rowAlt: '#f4f7f7',
      ink: '#1f2a33',
      muted: '#62707a',
      brand: '#8a959b',
      queryAccent: '#075668',
      border: '#d7dddf',
      borderSoft: '#e7ebec',
      green: '#168957',
      greenSoft: '#e5f6ec',
      greenBorder: '#98d6b6',
      amber: '#9a6a10',
      amberSoft: '#f6efd9',
      amberBorder: '#dcc179',
      reserved: '#9a553b',
      reservedSoft: '#f5e7e0',
      reservedBorder: '#d8ad9a',
      mutedSoft: '#eef1f2'
    };
  }

  function canvasToBlob(canvas) {
    return new Promise(resolve => canvas.toBlob(resolve, 'image/png'));
  }

  async function copySnapshotBlob(blob) {
    if (!navigator.clipboard || typeof ClipboardItem === 'undefined') return false;
    try {
      await navigator.clipboard.write([new ClipboardItem({ 'image/png': blob })]);
      return true;
    } catch (_) {
      return false;
    }
  }

  function canCopyImage() {
    return Boolean(navigator.clipboard && typeof ClipboardItem !== 'undefined');
  }

  function canShareSnapshot(blob) {
    if (!blob || !navigator.share || !navigator.canShare || typeof File === 'undefined') return false;
    try {
      return navigator.canShare({ files: [snapshotFile(blob)] });
    } catch (_) {
      return false;
    }
  }

  function snapshotFile(blob) {
    return new File([blob], activeSnapshotFileName || snapshotFileName(), { type: 'image/png' });
  }

  function downloadSnapshotBlob(blob) {
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = activeSnapshotFileName || snapshotFileName();
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    setTimeout(() => URL.revokeObjectURL(url), 1200);
  }

  function snapshotFileName() {
    const base = (currentSearch.keyword || 'domains').toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-+|-+$/g, '') || 'domains';
    return 'dmcheck-' + base + '.png';
  }

  function snapshotTime() {
    return new Date().toLocaleString(localeCode(), {
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
      hourCycle: 'h23'
    }).replace(',', '');
  }

  function localeCode() {
    return { en: 'en-US', zh: 'zh-CN', ja: 'ja-JP', ko: 'ko-KR', es: 'es-ES' }[currentLang] || 'en-US';
  }

  function drawFit(ctx, text, x, y, maxWidth) {
    const out = ellipsize(ctx, String(text || ''), maxWidth);
    ctx.fillText(out, x, y);
  }

  function ellipsize(ctx, text, maxWidth) {
    if (ctx.measureText(text).width <= maxWidth) return text;
    let lo = 0;
    let hi = text.length;
    while (lo < hi) {
      const mid = Math.ceil((lo + hi) / 2);
      if (ctx.measureText(text.slice(0, mid) + '...').width <= maxWidth) lo = mid;
      else hi = mid - 1;
    }
    return text.slice(0, lo) + '...';
  }

  function fillRoundRect(ctx, x, y, w, h, r, color) {
    ctx.fillStyle = color;
    ctx.beginPath();
    roundedPath(ctx, x, y, w, h, r);
    ctx.fill();
  }

  function strokeRoundRect(ctx, x, y, w, h, r) {
    ctx.beginPath();
    roundedPath(ctx, x, y, w, h, r);
    ctx.stroke();
  }

  function roundedPath(ctx, x, y, w, h, r) {
    if (ctx.roundRect) {
      ctx.roundRect(x, y, w, h, r);
      return;
    }
    const radius = Math.min(r, w / 2, h / 2);
    ctx.moveTo(x + radius, y);
    ctx.lineTo(x + w - radius, y);
    ctx.quadraticCurveTo(x + w, y, x + w, y + radius);
    ctx.lineTo(x + w, y + h - radius);
    ctx.quadraticCurveTo(x + w, y + h, x + w - radius, y + h);
    ctx.lineTo(x + radius, y + h);
    ctx.quadraticCurveTo(x, y + h, x, y + h - radius);
    ctx.lineTo(x, y + radius);
    ctx.quadraticCurveTo(x, y, x + radius, y);
    ctx.closePath();
  }

  function sansFont() {
    return '"Aptos", "Avenir Next", "Segoe UI", "Noto Sans", system-ui, sans-serif';
  }

  function monoFont() {
    return '"SF Mono", "Cascadia Code", "Roboto Mono", ui-monospace, monospace';
  }

  function openPanel(domain, row, restoreTarget) {
    panelRequest?.controller.abort();
    if (activeRow) {
      activeRow.classList.remove('active');
      activeRow.removeAttribute('aria-current');
    }
    activeRow = row;
    panelRestoreTarget = restoreTarget || row;
    row.classList.add('active');
    row.setAttribute('aria-current', 'true');

    panelTitle.textContent = domain;
    if (panelSubtitle) panelSubtitle.textContent = T('panelSummary');
    panelBody.innerHTML = '<p class="panel-status-hint" style="opacity:0.5">' + esc(T('panelLoading')) + '</p>';
    panel.hidden = false;
    panel.classList.add('open');
    panel.setAttribute('aria-hidden', 'false');
    panel.inert = false;
    panelOverlay.hidden = false;
    requestAnimationFrame(() => panelOverlay.classList.add('open'));
    panelClose.focus({ preventScroll: true });

    // The row has the summary already. A second preview request could overwrite live details.
    renderPanelPreview(currentSearch.results.get(domain));
    const retry = currentSearch.retryRequest;
    const request = retry?.domain === domain && !retry.controller.signal.aborted ? retry : requestDetails(domain);
    clearTimeout(request.timeout);
    panelRequest = request;
    request.result
      .then(data => {
        if (panelRequest !== request) return;
        if (panelSubtitle) panelSubtitle.textContent = T('panelLiveDetails');
        renderPanel(data);
      })
      .catch(() => {
        if (panelRequest !== request) return;
        if (panelSubtitle) panelSubtitle.textContent = '';
        panelBody.innerHTML = '<p class="panel-status-hint" style="color:var(--red)">' + esc(T('panelLoadFail')) + '</p>';
      });
  }

  function closePanel(restoreFocus) {
    panelRequest?.controller.abort();
    panelRequest = null;
    panel.classList.remove('open');
    panel.setAttribute('aria-hidden', 'true');
    panel.inert = true;
    panelOverlay.classList.remove('open');
    setTimeout(() => {
      if (panel.classList.contains('open')) return;
      panel.hidden = true;
      panelOverlay.hidden = true;
    }, 140);
    if (activeRow) {
      var row = activeRow;
      var restoreTarget = panelRestoreTarget;
      row.classList.remove('active');
      row.removeAttribute('aria-current');
      activeRow = null;
      panelRestoreTarget = null;
      if (restoreFocus !== false && restoreTarget && document.body.contains(restoreTarget)) {
        restoreTarget.focus({ preventScroll: true });
      }
    }
  }

  function renderPanelPreview(data) {
    let html = '<p class="panel-status-hint" style="opacity:0.55">' + esc(T('panelLoadingDetails')) + '</p>';

    if (data.status === 'available') {
      html += '<p class="panel-status-hint" style="color:var(--c-green)">' + esc(T('panelAvailable')) + '</p>';
      html += registrationPanelHtml(data);
      panelBody.innerHTML = html;
      return;
    }

    if (data.status === 'reserved') {
      html += '<p class="panel-status-hint" style="color:var(--c-orange)">' + esc(T('panelReserved')) + '</p>';
      panelBody.innerHTML = html;
      return;
    }

    if (data.status === 'unknown') {
      html += '<p class="panel-status-hint">' + esc(T('panelUnknown')) + '</p>';
      panelBody.innerHTML = html;
      return;
    }

    html += '<p class="panel-section-title">' + esc(T('sectionBasic')) + '</p>';
    html += '<div class="info-grid">';
    if (data.registered) html += infoRow(T('labelRegistered'), formatDate(data.registered));
    html += '</div>';
    panelBody.innerHTML = html;
  }

  function renderPanel(data) {
    let html = '';

    if (data.status === 'available') {
      html += '<p class="panel-status-hint" style="color:var(--c-green)">' + esc(T('panelAvailable')) + '</p>';
      html += registrationPanelHtml(data);
      panelBody.innerHTML = html;
      return;
    }

    if (data.status === 'reserved') {
      html += '<p class="panel-status-hint" style="color:var(--c-orange)">' + esc(T('panelReserved')) + '</p>';
      if (data.raw_whois) {
        html += '<p class="panel-section-title">' + esc(T('sectionRawWhois')) + '</p>' +
          '<pre class="raw-whois-pre">' + esc(data.raw_whois) + '</pre>';
      }
      panelBody.innerHTML = html;
      return;
    }

    if (data.status === 'unknown') {
      html += '<p class="panel-status-hint">' + esc(T('panelUnknown')) + '</p>';
      if (data.raw_whois) {
        html += '<p class="panel-section-title">' + esc(T('sectionRawWhois')) + '</p>' +
          '<pre class="raw-whois-pre">' + esc(data.raw_whois) + '</pre>';
      }
      panelBody.innerHTML = html;
      return;
    }

    var d = esc(data.domain);
    html += '<div class="preview-placeholder">' +
        '<p class="preview-placeholder-title">' + esc(T('previewPlaceholderTitle')) + '</p>' +
        '<p class="preview-placeholder-text">' + esc(T('previewPlaceholderText')) + '</p>' +
        '<button type="button" class="preview-load-btn">' + esc(T('loadPreviewBtn')) + '</button>' +
      '</div>' +
      '<div class="preview-site-link">' +
        '<a href="http://' + d + '" target="_blank" rel="noopener">' + d + ' ↗</a>' +
      '</div>';

    html += '<p class="panel-section-title">' + esc(T('sectionBasic')) + '</p>';
    html += '<div class="info-grid">';
    if (data.registered) html += infoRow(T('labelRegistered'), formatDate(data.registered));
    if (data.expires) html += infoRow(T('labelExpires'), formatDate(data.expires));
    if (data.updated) html += infoRow(T('labelUpdated'), formatDate(data.updated));
    if (data.registrar) html += infoRow(T('labelRegistrar'), esc(data.registrar));
    html += '</div>';

    if (data.nameservers && data.nameservers.length) {
      html += '<p class="panel-section-title">' + esc(T('sectionDNS')) + '</p>';
      html += '<div class="info-grid">';
      data.nameservers.forEach((ns, i) => {
        html += infoRow('NS' + (i + 1), esc(ns));
      });
      html += '</div>';
    }

    if (data.domain_status && data.domain_status.length) {
      html += '<p class="panel-section-title">' + esc(T('sectionStatus')) + '</p>';
      data.domain_status.forEach(s => {
        html += formatStatusCode(s);
      });
    }

    if (data.raw_whois) {
      html += '<p class="panel-section-title">' + esc(T('sectionRawWhois')) + '</p>' +
        '<pre class="raw-whois-pre">' + esc(data.raw_whois) + '</pre>';
    }

    panelBody.innerHTML = html;
    bindPanelPreview(data.domain);
  }

  function bindPanelPreview(domain) {
    const btn = panelBody.querySelector('.preview-load-btn');
    if (!btn) return;
    btn.addEventListener('click', () => loadPreview(domain));
  }

  function loadPreview(domain) {
    const wrap = panelBody.querySelector('.preview-placeholder');
    if (!wrap) return;
    wrap.className = 'preview-shot-wrap preview-shot-loading';
    wrap.innerHTML = '<p class="panel-status-hint">' + esc(T('previewLoading')) + '</p>';
    loadPanelFavicon(domain);

    const img = document.createElement('img');
    img.className = 'preview-shot';
    img.alt = T('screenshotAlt');
    img.loading = 'lazy';
    img.addEventListener('load', () => {
      wrap.className = 'preview-shot-wrap';
      wrap.innerHTML = '';
      wrap.appendChild(img);
    });
    img.addEventListener('error', () => {
      wrap.className = 'preview-placeholder preview-placeholder-error';
      wrap.innerHTML = '<p class="preview-placeholder-title">' + esc(T('previewLoadFail')) + '</p>';
    });
    img.src = 'https://screenshot.domains/' + encodeURIComponent(domain);
  }

  function loadPanelFavicon(domain) {
    const siteLink = panelBody.querySelector('.preview-site-link');
    if (!siteLink || siteLink.querySelector('.preview-favicon')) return;
    const img = document.createElement('img');
    img.className = 'preview-favicon';
    img.alt = '';
    img.loading = 'lazy';
    img.src = 'https://favicon.im/' + encodeURIComponent(domain);
    siteLink.prepend(img);
  }

  function infoRow(label, value) {
    return '<span class="info-label">' + esc(label) + '</span><span class="info-value">' + value + '</span>';
  }

  function registrationPanelHtml(data) {
    const options = registrationOptions(data);
    let html = '<p class="panel-section-title">' + esc(T('sectionRegistrationOptions')) + '</p>';
    if (!options.length) {
      return html + '<p class="panel-status-hint">' + esc(T('registrationNoPrices')) + '</p>';
    }
    html += '<div class="registrar-list">';
    options.forEach(option => {
      const hasPrice = Boolean(option.registration_usd);
      const priceText = hasPrice ? formatUSD(option.registration_usd) + T('pricePerYearShort') : T('priceUnavailable');
      const renewText = option.renewal_usd ? T('renewalPrice').replace('{price}', formatUSD(option.renewal_usd)) : T('renewalUnknown');
      const source = option.source_url ? '<a href="' + esc(option.source_url) + '" target="_blank" rel="noopener noreferrer">' + esc(T('priceSource')) + '</a>' : '';
      html += '<div class="registrar-option' + (option.is_lowest ? ' lowest' : '') + '">' +
        '<div class="registrar-main">' +
          '<strong>' + esc(option.registrar_name) + '</strong>' +
          (option.is_lowest ? '<span class="lowest-mark">' + esc(T('lowestPrice')) + '</span>' : '') +
        '</div>' +
        '<div class="registrar-price">' + esc(priceText) + '</div>' +
        '<div class="registrar-meta">' + esc(renewText) + (source ? ' · ' + source : '') + '</div>' +
        '<a class="registrar-register" href="' + esc(option.register_url) + '" target="_blank" rel="' + esc(optionRel(option)) + '">' +
          esc(T('registerAt').replace('{registrar}', option.registrar_name)) +
        '</a>' +
      '</div>';
    });
    html += '</div>';
    const updated = options.find(option => option.updated_at);
    if (updated) {
      html += '<p class="price-disclaimer">' + esc(T('priceDisclaimer').replace('{date}', updated.updated_at)) + '</p>';
    }
    return html;
  }

  function registrationOptions(data) {
    return Array.isArray(data && data.registration_options) ? data.registration_options : [];
  }

  function lowestRegistrationOption(data) {
    return registrationOptions(data).find(option => option.is_lowest) || null;
  }

  function formatUSD(value) {
    const n = Number(value);
    if (!Number.isFinite(n) || n <= 0) return '';
    return '$' + n.toFixed(2);
  }

  function optionRel(option) {
    return option && option.sponsored ? 'noopener noreferrer sponsored' : 'noopener noreferrer';
  }

  function formatStatusCode(raw) {
    const code = raw.split(/\s/)[0];
    const clean = code.toLowerCase().replace(/[^a-z]/g, '');
    const tKey = STATUS_KEY_MAP[clean];
    const desc = tKey ? T(tKey) : '';
    return '<div class="status-code"><code>' + esc(code) + '</code>' +
      (desc ? '<span class="status-code-desc">' + desc + '</span>' : '') + '</div>';
  }

  function parseDate(s) {
    if (!s) return null;
    var d = new Date(s);
    return isNaN(d) ? null : d;
  }

  function shortDate(s) {
    if (!s) return '';
    var date = parseDate(s);
    if (!date) return s.substring(0, 7);
    var now = new Date();
    var today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
    var target = new Date(date.getFullYear(), date.getMonth(), date.getDate());
    var diff = Math.floor((today - target) / 86400000);
    if (diff === 0) return T('dateToday');
    if (diff === 1) return T('dateYesterday');
    if (diff >= 2 && diff <= 6) return T('dateDaysAgo').replace('{n}', diff);
    return formatDate(s);
  }

  function formatDate(s) {
    if (!s) return '-';
    var d = parseDate(s);
    if (!d) return s.substring(0, 10);
    return d.getFullYear() + '-' + String(d.getMonth() + 1).padStart(2, '0') + '-' + String(d.getDate()).padStart(2, '0');
  }

  function esc(s) {
    if (!s) return '';
    const d = document.createElement('div');
    d.textContent = s;
    return d.innerHTML;
  }

  init();
})();
