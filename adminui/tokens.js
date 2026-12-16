'use strict';

(() => {
  const $ = id => document.getElementById(id);
  const lang = new URLSearchParams(location.search).get('lang') || navigator.language;
  const zh = /^zh\b/i.test(lang);
  const text = zh ? {
    admin: '站长验证', key: '管理员密钥', enter: '进入 Token 管理', logout: '退出', examples: 'API 示例',
    title: 'API Token', create: '生成 Token', generate: '生成', note: '备注', example: '例如，项目 A',
    tail: '尾号', created: '创建时间', used: '最近使用', status: '状态', action: '操作',
    never: '从未使用', active: '有效', revoked: '已撤销', empty: '还没有发放 Token',
    issued: 'Token 已生成', once: '完整 Token 只显示这一次。请复制并私下交给申请人。',
    copy: '复制 Token', copied: '已复制', manual: '请手动复制已选中的 Token。', close: '关闭', cancel: '取消',
    revoke: '撤销', confirm: '撤销 Token？', impact: '撤销后，使用它的脚本将无法继续查询。',
    invalid: '管理员密钥不正确，请重新输入。', limit: '尝试次数过多，请稍等一分钟再试。',
    expired: '会话已失效，请重新验证。', secure: '请通过 HTTPS 或本机回环地址访问管理页。',
    noteError: '请填写 1 至 80 个字符的备注。', duplicate: '该 Token 已生成。若未保存，请在列表中撤销后重新生成。',
    error: '操作未完成，请稍后重试。', uncertain: '未收到确认。可重试同一次操作，或关闭弹窗查看列表。',
    refresh: '无法获取最新列表，请刷新页面。'
  } : {
    admin: 'Site operator access', key: 'Admin key', enter: 'Manage tokens', logout: 'Sign out', examples: 'API playground',
    title: 'API tokens', create: 'Create token', generate: 'Create', note: 'Note', example: 'e.g. Project A',
    tail: 'Ending', created: 'Created', used: 'Last used', status: 'Status', action: 'Action',
    never: 'Never used', active: 'Active', revoked: 'Revoked', empty: 'No tokens issued yet',
    issued: 'Token created', once: 'Copy the token now and share it privately. You won’t see it again.',
    copy: 'Copy token', copied: 'Copied', manual: 'Copy the selected token manually.', close: 'Close', cancel: 'Cancel',
    revoke: 'Revoke', confirm: 'Revoke this token?', impact: 'Scripts using it will stop working. This action is permanent.',
    invalid: 'Incorrect admin key. Try again.', limit: 'Too many attempts. Try again in a minute.',
    expired: 'Session expired. Sign in again.', secure: 'Open this page over HTTPS or on localhost.',
    noteError: 'Enter a note of 1 to 80 characters.', duplicate: 'Already issued. If you lost the token, revoke it before creating another.',
    error: 'Could not complete the operation. Please try again.', uncertain: 'No confirmation received. Retry this request or close to check the list.',
    refresh: 'Unable to update the list. Refresh the page to try again.'
  };
  document.documentElement.lang = zh ? 'zh-CN' : 'en';
  document.title = text.title + ' · dmcheck';
  if (zh) {
    $('language').href = '?lang=en';
    $('language').hreflang = 'en';
    $('language').textContent = 'English';
  }
  for (const el of document.querySelectorAll('[data-label]')) el.textContent = text[el.dataset.label];
  $('note').placeholder = text.example;

  let csrf = '';
  let expiry;
  let revision = 0;
  let requestID;
  let revokeID;

  function reset(message = '') {
    clearTimeout(expiry);
    csrf = '';
    revision++;
    $('secret').value = $('key').value = $('note').value = '';
    $('revokeTarget').textContent = '';
    for (const dialog of document.querySelectorAll('dialog[open]')) dialog.close();
    $('records').replaceChildren();
    $('list').hidden = $('empty').hidden = $('management').hidden = $('logout').hidden = true;
    $('login').hidden = false;
    $('loginError').textContent = message;
    $('key').focus();
  }

  async function request(path, body) {
    const options = { mode: 'same-origin', cache: 'no-store', redirect: 'error', signal: AbortSignal.timeout(15000) };
    if (body) {
      options.method = 'POST';
      options.headers = { 'Content-Type': 'application/json' };
      if (csrf) options.headers['X-CSRF-Token'] = csrf;
      options.body = JSON.stringify(body);
    }
    const response = await fetch('/admin/api/' + path, options);
    if (!response.ok) {
      if (csrf && [401, 403].includes(response.status)) reset(text.expired);
      throw response.status;
    }
    if (response.status !== 204) return response.json();
  }

  function date(value) {
    if (!value) return text.never;
    const d = new Date(value);
    const two = n => String(n).padStart(2, '0');
    return d.getFullYear() + '-' + two(d.getMonth()+1) + '-' + two(d.getDate()) + ' ' + two(d.getHours()) + ':' + two(d.getMinutes());
  }

  function row(item) {
    const tr = document.createElement('tr');
    const cell = (value, label) => {
      const td = tr.insertCell();
      td.textContent = value;
      if (label) td.dataset.label = label;
      return td;
    };
    cell(item.note).dir = 'auto';
    cell('••••' + item.tail);
    cell(date(item.created_at), text.created);
    cell(date(item.last_used_at), text.used);
    const badge = document.createElement('span');
    badge.className = 'badge';
    badge.textContent = item.revoked_at ? text.revoked : text.active;
    cell('').append(badge);
    const action = cell('');
    if (item.revoked_at) {
      tr.className = 'inactive';
    } else {
      const button = document.createElement('button');
      button.type = 'button';
      button.textContent = text.revoke;
      button.setAttribute('aria-label', text.revoke + ' ' + item.note + ' ' + item.tail);
      button.onclick = () => {
        revokeID = item.id;
        $('revokeTarget').textContent = item.note + ' · ••••' + item.tail;
        $('revokeError').textContent = '';
        $('revoke').showModal();
      };
      action.append(button);
    }
    return tr;
  }

  async function refresh() {
    if (!csrf) return;
    const version = ++revision;
    try {
      const {tokens} = await request('tokens');
      if (revision !== version) return;
      $('records').replaceChildren(...tokens.map(row));
      $('list').hidden = !tokens.length;
      $('empty').hidden = !!tokens.length;
      $('listError').textContent = '';
    } catch {
      if (revision === version) $('listError').textContent = text.refresh;
    }
  }

  async function enter(login) {
    const submit = $('credentials').querySelector('button');
    submit.disabled = true;
    try {
      const result = await request(login ? 'login' : 'session', login ? {key: $('key').value} : null);
      csrf = result.csrf;
      expiry = setTimeout(() => reset(text.expired), result.expires_in * 1000);
      $('login').hidden = true;
      $('management').hidden = $('logout').hidden = false;
      $('newToken').focus();
      await refresh();
    } catch (status) {
      if (status === 401) reset(login ? text.invalid : '');
      else reset(status === 429 ? text.limit : status === 403 ? text.secure : text.error);
    } finally {
      $('key').value = '';
      submit.disabled = false;
    }
  }

  $('credentials').onsubmit = event => {
    event.preventDefault();
    if (!$('credentials').querySelector('button').disabled) enter(true);
  };
  $('logout').onclick = async () => {
    try {
      await request('logout', {});
      reset();
    } catch {
      if (csrf) $('listError').textContent = text.error;
    }
  };

  for (const button of document.querySelectorAll('[data-close]')) {
    button.onclick = () => {
      $('secret').value = '';
      button.closest('dialog').close();
    };
  }
  $('newToken').onclick = () => {
    requestID = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('');
    $('note').value = $('issueError').textContent = '';
    $('issue').showModal();
  };
  function pending(dialog, busy) {
    for (const el of dialog.querySelectorAll('button, input')) el.disabled = busy;
    dialog.oncancel = busy ? event => event.preventDefault() : null;
  }
  $('issueForm').onsubmit = async event => {
    event.preventDefault();
    if ($('note').disabled) return;
    const note = $('note').value.trim();
    if (!note || Array.from(note).length > 80) {
      $('issueError').textContent = text.noteError;
      return;
    }
    pending($('issue'), true);
    try {
      const result = await request('tokens', {note, request_id: requestID});
      if (!csrf || !$('issue').open) return;
      $('issue').close();
      $('copy').textContent = text.copy;
      $('copyError').textContent = '';
      $('secret').value = result.token;
      $('issued').showModal();
    } catch (status) {
      $('issueError').textContent = status === 409 ? text.duplicate : status === 400 ? text.noteError : text.uncertain;
    } finally {
      pending($('issue'), false);
      refresh();
    }
  };
  $('copy').onclick = async () => {
    try {
      await navigator.clipboard.writeText($('secret').value);
      $('copy').textContent = text.copied;
      $('copyError').textContent = '';
    } catch {
      $('secret').select();
      $('copyError').textContent = text.manual;
    }
  };
  $('issued').oncancel = $('issued').onclose = () => { $('secret').value = ''; };
  $('confirmRevoke').onclick = async () => {
    pending($('revoke'), true);
    try {
      await request('tokens/' + revokeID + '/revoke', {});
      $('revoke').close();
    } catch (status) {
      if (status === 404) $('revoke').close();
      else $('revokeError').textContent = text.error;
    } finally {
      pending($('revoke'), false);
      refresh();
    }
  };
  window.addEventListener('pagehide', () => reset());
  window.addEventListener('pageshow', event => { if (event.persisted) enter(false); });
  window.addEventListener('focus', () => { if (!document.querySelector('dialog[open]')) refresh(); });
  if (window.isSecureContext) enter(false);
  else {
    reset(text.secure);
    $('credentials').querySelector('button').disabled = $('key').disabled = true;
  }
})();
