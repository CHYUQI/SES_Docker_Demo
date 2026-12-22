/*
 * SES 管理台前端逻辑
 * 仅访问同域 /api/* 与 /healthz，所有数据均来自 v1.0.0-FROZEN 契约。
 */
(function () {
  'use strict';

  var KEY_STORAGE = 'ses_api_key';

  var state = {
    senders: [],
    templates: [],
    subscribers: [],
    topics: [],
    emails: { page: 1, page_size: 20, total: 0, pages: 1 }
  };

  // ---------------- 基础工具 ----------------

  function $(selector, root) {
    return (root || document).querySelector(selector);
  }

  function el(tag, text, className) {
    var node = document.createElement(tag);
    if (text !== undefined && text !== null) {
      node.textContent = String(text);
    }
    if (className) {
      node.className = className;
    }
    return node;
  }

  function button(text, className, onClick) {
    var node = el('button', text, className || 'btn small');
    node.type = 'button';
    node.addEventListener('click', onClick);
    return node;
  }

  // 统一从 form.elements 取控件，避免 form.name / form.mode 这类内置属性或兼容性歧义
  function field(form, name) {
    return form.elements[name];
  }

  function emptyRow(tbody, colSpan, text) {
    tbody.textContent = '';
    var tr = el('tr');
    var td = el('td', text || '暂无数据', 'empty');
    td.colSpan = colSpan;
    tr.appendChild(td);
    tbody.appendChild(tr);
  }

  function fmtTime(value) {
    if (!value) {
      return '—';
    }
    var date = new Date(value);
    if (isNaN(date.getTime())) {
      return value;
    }
    return date.toLocaleString('zh-CN', { hour12: false });
  }

  function statusBadge(status) {
    var map = {
      queued: ['warn', 'queued'],
      sent: ['ok', 'sent'],
      failed: ['err', 'failed']
    };
    var item = map[status] || ['', status || '—'];
    return el('span', item[1], 'badge ' + item[0]);
  }

  var toastTimer = null;

  function toast(message, kind) {
    var node = $('#toast');
    if (!node) {
      return;
    }
    node.textContent = message;
    node.className = 'toast show ' + (kind === 'error' ? 'error' : 'ok');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(function () {
      node.className = 'toast';
    }, 4000);
  }

  function setResult(id, message, kind) {
    var node = document.getElementById(id);
    if (!node) {
      return;
    }
    node.textContent = message;
    node.className = 'result' + (kind ? ' ' + kind : '');
  }

  // ---------------- HTTP ----------------

  function apiKey() {
    try {
      return localStorage.getItem(KEY_STORAGE) || '';
    } catch (err) {
      return '';
    }
  }

  /**
   * 统一请求封装。错误响应体形如 {"error": "..."}，直接透出 error 字段。
   * opts.allowError 为 true 时，非 2xx 但响应体可解析的情况也返回数据（用于 /healthz 的 503）。
   */
  function api(method, path, body, opts) {
    opts = opts || {};
    var headers = {};
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json; charset=utf-8';
    }
    var key = apiKey();
    if (key) {
      headers['X-API-Key'] = key;
    }

    return fetch(path, {
      method: method,
      headers: headers,
      body: body === undefined ? undefined : JSON.stringify(body)
    }).catch(function (err) {
      throw new Error('网络请求失败：' + err.message);
    }).then(function (res) {
      return res.text().then(function (text) {
        var data = null;
        if (text) {
          try {
            data = JSON.parse(text);
          } catch (err) {
            data = null;
          }
        }
        if (!res.ok && !(opts.allowError && data)) {
          var message = data && data.error ? data.error : 'HTTP ' + res.status;
          if (res.status === 401) {
            message = '未授权，请检查 API Key（' + message + '）';
          }
          var error = new Error(message);
          error.status = res.status;
          throw error;
        }
        return data;
      });
    });
  }

  // ---------------- 健康探针 ----------------

  function refreshHealth() {
    var node = $('#health');
    return api('GET', '/healthz', undefined, { allowError: true }).then(function (data) {
      if (!node) {
        return;
      }
      if (!data) {
        node.textContent = '探针不可用';
        node.className = 'health err';
        return;
      }
      var healthy = data.status === 'ok' && data.db === 'ok' && data.mq === 'ok';
      node.textContent = 'DB ' + (data.db || '?') + ' · MQ ' + (data.mq || '?') +
        (data.hostname ? ' · ' + data.hostname : '');
      node.className = 'health ' + (healthy ? 'ok' : 'warn');
    }).catch(function () {
      if (node) {
        node.textContent = '探针不可用';
        node.className = 'health err';
      }
    });
  }

  // ---------------- 发件箱 ----------------

  function loadSenders() {
    return api('GET', '/api/senders').then(function (data) {
      state.senders = (data && data.items) || [];
      renderSenders();
      fillSenderSelects();
    }).catch(function (err) {
      emptyRow($('#senders-tbody'), 9, err.message);
    });
  }

  function renderSenders() {
    var tbody = $('#senders-tbody');
    if (!tbody) {
      return;
    }
    if (!state.senders.length) {
      emptyRow(tbody, 9, '暂无发件箱，请先在下方绑定。');
      return;
    }
    tbody.textContent = '';
    state.senders.forEach(function (sender) {
      var tr = el('tr');
      tr.appendChild(el('td', sender.id));
      tr.appendChild(el('td', sender.email));
      tr.appendChild(el('td', sender.display_name || '—'));
      tr.appendChild(el('td', sender.mode === 'smtp' ? 'smtp' : 'mock'));
      tr.appendChild(el('td', sender.mode === 'smtp'
        ? (sender.smtp_host || '—') + ':' + (sender.smtp_port || '—')
        : '—'));
      tr.appendChild(el('td', sender.has_password ? '已设置' : '未设置'));
      tr.appendChild(el('td', sender.is_default ? '是' : '否'));
      tr.appendChild(el('td', fmtTime(sender.created_at)));

      var ops = el('td', null, 'ops');
      if (!sender.is_default) {
        ops.appendChild(button('设为默认', 'btn small', function () {
          setDefaultSender(sender);
        }));
      }
      ops.appendChild(button('解绑', 'btn small danger', function () {
        deleteSender(sender);
      }));
      tr.appendChild(ops);
      tbody.appendChild(tr);
    });
  }

  function fillSenderSelects() {
    document.querySelectorAll('select[data-sender-select]').forEach(function (select) {
      var current = select.value;
      select.textContent = '';
      var none = el('option', '默认发件箱');
      none.value = '';
      select.appendChild(none);
      state.senders.forEach(function (sender) {
        var option = el('option', sender.email + (sender.is_default ? '（默认）' : '') +
          ' · ' + (sender.mode === 'smtp' ? 'smtp' : 'mock'));
        option.value = String(sender.id);
        select.appendChild(option);
      });
      select.value = current;
      if (select.value !== current) {
        select.value = '';
      }
    });
  }

  function setDefaultSender(sender) {
    api('PUT', '/api/senders/' + sender.id + '/default').then(function () {
      toast('已将 ' + sender.email + ' 设为默认发件箱');
      return loadSenders();
    }).catch(function (err) {
      toast(err.message, 'error');
    });
  }

  function deleteSender(sender) {
    if (!confirm('确认解绑 ' + sender.email + '？历史邮件的发件地址快照会保留。')) {
      return;
    }
    api('DELETE', '/api/senders/' + sender.id).then(function () {
      toast('已解绑 ' + sender.email);
      return loadSenders();
    }).catch(function (err) {
      toast(err.message, 'error');
    });
  }

  function syncSenderMode() {
    var form = $('#sender-form');
    if (!form) {
      return;
    }
    var isSmtp = field(form, 'mode').value === 'smtp';
    ['smtp_host', 'smtp_port', 'smtp_user', 'smtp_pass'].forEach(function (name) {
      field(form, name).disabled = !isSmtp;
    });
  }

  function submitSender(event) {
    event.preventDefault();
    var form = event.target;
    var mode = field(form, 'mode').value;
    var payload = {
      email: field(form, 'email').value.trim(),
      display_name: field(form, 'display_name').value.trim(),
      mode: mode
    };
    // 仅在勾选时提交 is_default，避免显式 false 覆盖“首个发件箱自动置默认”的库级规则
    if (field(form, 'is_default').checked) {
      payload.is_default = true;
    }
    if (mode === 'smtp') {
      payload.smtp_host = field(form, 'smtp_host').value.trim();
      payload.smtp_port = Number(field(form, 'smtp_port').value || 587);
      payload.smtp_user = field(form, 'smtp_user').value.trim();
      payload.smtp_pass = field(form, 'smtp_pass').value;
      if (!payload.smtp_host) {
        toast('mode=smtp 时 SMTP 主机必填', 'error');
        return;
      }
    }
    api('POST', '/api/senders', payload).then(function () {
      toast('发件箱已绑定');
      form.reset();
      syncSenderMode();
      return loadSenders();
    }).catch(function (err) {
      toast(err.message, 'error');
    });
  }

  // ---------------- 订阅者 ----------------

  function loadSubscribers() {
    var form = $('#sub-filter');
    var params = new URLSearchParams();
    var topic = (field(form, 'topic').value || '').trim().toLowerCase();
    var active = field(form, 'active').value;
    if (topic) {
      params.set('topic', topic);
    }
    if (active) {
      params.set('active', active);
    }
    var query = params.toString();
    return api('GET', '/api/subscribers' + (query ? '?' + query : '')).then(function (data) {
      state.subscribers = (data && data.items) || [];
      state.topics = (data && data.topics) || [];
      renderSubscribers();
      renderTopicOptions();
    }).catch(function (err) {
      emptyRow($('#subscribers-tbody'), 7, err.message);
    });
  }

  function renderSubscribers() {
    var tbody = $('#subscribers-tbody');
    if (!tbody) {
      return;
    }
    if (!state.subscribers.length) {
      emptyRow(tbody, 7, '暂无订阅者。');
      return;
    }
    tbody.textContent = '';
    state.subscribers.forEach(function (item) {
      var tr = el('tr');
      tr.appendChild(el('td', item.id));
      tr.appendChild(el('td', item.email));
      tr.appendChild(el('td', item.topic));
      tr.appendChild(el('td', null)).appendChild(
        el('span', item.active ? 'true' : 'false', 'badge ' + (item.active ? 'ok' : ''))
      );
      tr.appendChild(el('td', item.token));
      tr.appendChild(el('td', fmtTime(item.created_at)));
      var ops = el('td', null, 'ops');
      ops.appendChild(button('删除', 'btn small danger', function () {
        deleteSubscriber(item);
      }));
      tr.appendChild(ops);
      tbody.appendChild(tr);
    });
  }

  function renderTopicOptions() {
    var list = $('#topic-options');
    if (!list) {
      return;
    }
    list.textContent = '';
    state.topics.forEach(function (topic) {
      var option = document.createElement('option');
      option.value = topic;
      list.appendChild(option);
    });
  }

  function deleteSubscriber(item) {
    if (!confirm('确认删除订阅记录 ' + item.email + '（' + item.topic + '）？')) {
      return;
    }
    api('DELETE', '/api/subscribers/' + item.id).then(function () {
      toast('已删除订阅记录');
      return loadSubscribers();
    }).catch(function (err) {
      toast(err.message, 'error');
    });
  }

  function submitSubscriber(event) {
    event.preventDefault();
    var form = event.target;
    var payload = { email: field(form, 'email').value.trim() };
    var topic = (field(form, 'topic').value || '').trim().toLowerCase();
    if (topic) {
      payload.topic = topic;
    }
    api('POST', '/api/public/subscribe', payload).then(function (data) {
      toast('订阅成功，退订 token：' + data.token);
      form.reset();
      return loadSubscribers();
    }).catch(function (err) {
      toast(err.message, 'error');
    });
  }

  // ---------------- 模板 ----------------

  function loadTemplates() {
    return api('GET', '/api/templates').then(function (data) {
      state.templates = (data && data.items) || [];
      renderTemplates();
      fillTemplateSelects();
    }).catch(function (err) {
      emptyRow($('#templates-tbody'), 6, err.message);
    });
  }

  function renderTemplates() {
    var tbody = $('#templates-tbody');
    if (!tbody) {
      return;
    }
    if (!state.templates.length) {
      emptyRow(tbody, 6, '暂无模板。');
      return;
    }
    tbody.textContent = '';
    state.templates.forEach(function (item) {
      var tr = el('tr');
      tr.appendChild(el('td', item.id));
      tr.appendChild(el('td', item.name));
      tr.appendChild(el('td', item.subject));
      var bodyCell = el('td', item.body, 'wrap');
      tr.appendChild(bodyCell);
      tr.appendChild(el('td', fmtTime(item.created_at)));
      var ops = el('td', null, 'ops');
      ops.appendChild(button('删除', 'btn small danger', function () {
        deleteTemplate(item);
      }));
      tr.appendChild(ops);
      tbody.appendChild(tr);
    });
  }

  function fillTemplateSelects() {
    document.querySelectorAll('select[data-template-select]').forEach(function (select) {
      var current = select.value;
      select.textContent = '';
      var none = el('option', '不使用模板');
      none.value = '';
      select.appendChild(none);
      state.templates.forEach(function (template) {
        var option = el('option', template.name);
        option.value = String(template.id);
        select.appendChild(option);
      });
      select.value = current;
      if (select.value !== current) {
        select.value = '';
      }
    });
  }

  function deleteTemplate(template) {
    if (!confirm('确认删除模板 ' + template.name + '？已发送邮件不受影响。')) {
      return;
    }
    api('DELETE', '/api/templates/' + template.id).then(function () {
      toast('模板已删除');
      return loadTemplates();
    }).catch(function (err) {
      toast(err.message, 'error');
    });
  }

  function submitTemplate(event) {
    event.preventDefault();
    var form = event.target;
    // 注意：form.name 是 HTMLFormElement 的内置属性，取控件必须走 elements
    var payload = {
      name: field(form, 'name').value.trim(),
      subject: field(form, 'subject').value.trim(),
      body: field(form, 'body').value
    };
    api('POST', '/api/templates', payload).then(function () {
      toast('模板已创建');
      form.reset();
      return loadTemplates();
    }).catch(function (err) {
      toast(err.message, 'error');
    });
  }

  function findTemplate(id) {
    for (var i = 0; i < state.templates.length; i += 1) {
      if (String(state.templates[i].id) === String(id)) {
        return state.templates[i];
      }
    }
    return null;
  }

  function fillFromTemplate(form) {
    var template = findTemplate(field(form, 'template_id').value);
    if (!template) {
      toast('请先选择一个模板', 'error');
      return;
    }
    field(form, 'subject').value = template.subject;
    field(form, 'body').value = template.body;
    toast('已填入模板内容，可直接修改');
  }

  // ---------------- 发送 ----------------

  function parseVars(text) {
    var trimmed = (text || '').trim();
    if (!trimmed) {
      return {};
    }
    var value;
    try {
      value = JSON.parse(trimmed);
    } catch (err) {
      throw new Error('模板变量不是合法 JSON');
    }
    if (value === null || typeof value !== 'object' || Array.isArray(value)) {
      throw new Error('模板变量必须是 JSON 对象');
    }
    return value;
  }

  function submitSend(event) {
    event.preventDefault();
    var form = event.target;
    var templateId = field(form, 'template_id').value;
    var subject = field(form, 'subject').value.trim();
    var body = field(form, 'body').value;
    var vars;
    try {
      vars = parseVars(field(form, 'vars').value);
    } catch (err) {
      toast(err.message, 'error');
      return;
    }
    if (!templateId && (!subject || !body.trim())) {
      toast('未选择模板时，主题与正文均不能为空', 'error');
      return;
    }
    var payload = { to: field(form, 'to').value.trim(), vars: vars };
    if (field(form, 'sender_id').value) {
      payload.sender_id = Number(field(form, 'sender_id').value);
    }
    if (templateId) {
      payload.template_id = Number(templateId);
    }
    if (subject) {
      payload.subject = subject;
    }
    if (body.trim()) {
      payload.body = body;
    }

    api('POST', '/api/send', payload).then(function (data) {
      setResult('send-result', '已入队：邮件 ID ' + data.id + ' · status=' + data.status +
        ' · 处理节点 ' + data.handler_host, 'ok');
      toast('已入队，正在异步投递');
    }).catch(function (err) {
      setResult('send-result', '发送失败：' + err.message, 'err');
      toast(err.message, 'error');
    });
  }

  function submitBroadcast(event) {
    event.preventDefault();
    var form = event.target;
    var templateId = field(form, 'template_id').value;
    var subject = field(form, 'subject').value.trim();
    var body = field(form, 'body').value;
    var topic = (field(form, 'topic').value || '').trim().toLowerCase();
    if (!topic) {
      toast('群发必须指定 topic，全部活跃订阅者请填 all', 'error');
      return;
    }
    var vars;
    try {
      vars = parseVars(field(form, 'vars').value);
    } catch (err) {
      toast(err.message, 'error');
      return;
    }
    if (!templateId && (!subject || !body.trim())) {
      toast('未选择模板时，邮件主题与正文均不能为空', 'error');
      return;
    }
    var payload = {
      topic: topic,
      template_id: templateId ? Number(templateId) : null,
      vars: vars
    };
    if (field(form, 'sender_id').value) {
      payload.sender_id = Number(field(form, 'sender_id').value);
    }
    if (subject) {
      payload.subject = subject;
    }
    if (body.trim()) {
      payload.body = body;
    }

    api('POST', '/api/broadcast', payload).then(function (data) {
      if (data.enqueued === 0) {
        setResult('broadcast-result', 'topic=' + data.topic + ' 下没有活跃订阅者，未入队（enqueued=0，HTTP 200）。');
      } else {
        setResult('broadcast-result', '已入队 ' + data.enqueued + ' 封 · topic=' + data.topic +
          ' · 处理节点 ' + data.handler_host, 'ok');
      }
      toast('群发已入队');
    }).catch(function (err) {
      setResult('broadcast-result', '群发失败：' + err.message, 'err');
      toast(err.message, 'error');
    });
  }

  // ---------------- 发送日志 ----------------

  function loadEmails(page) {
    var form = $('#email-filter');
    if (page) {
      state.emails.page = page;
    }
    state.emails.page_size = Number(field(form, 'page_size').value || 20);
    var params = new URLSearchParams();
    params.set('page', String(state.emails.page));
    params.set('page_size', String(state.emails.page_size));
    if (field(form, 'status').value) {
      params.set('status', field(form, 'status').value);
    }

    return api('GET', '/api/emails?' + params.toString()).then(function (data) {
      var items = (data && data.items) || [];
      state.emails.total = (data && data.total) || 0;
      state.emails.page = (data && data.page) || state.emails.page;
      state.emails.page_size = (data && data.page_size) || state.emails.page_size;
      state.emails.pages = Math.max(1, Math.ceil(state.emails.total / state.emails.page_size));
      renderEmails(items);
      updatePager();
    }).catch(function (err) {
      emptyRow($('#emails-tbody'), 10, err.message);
    });
  }

  function renderEmails(items) {
    var tbody = $('#emails-tbody');
    if (!tbody) {
      return;
    }
    if (!items.length) {
      emptyRow(tbody, 10, '暂无邮件记录。');
      return;
    }
    tbody.textContent = '';
    items.forEach(function (item) {
      var tr = el('tr');
      tr.appendChild(el('td', item.id));
      tr.appendChild(el('td', item.from_addr));
      tr.appendChild(el('td', item.to_addr));
      tr.appendChild(el('td', item.subject, 'wrap'));
      var statusCell = el('td');
      statusCell.appendChild(statusBadge(item.status));
      tr.appendChild(statusCell);
      tr.appendChild(el('td', item.worker_host || '—'));
      tr.appendChild(el('td', item.last_error || '—', 'wrap'));
      tr.appendChild(el('td', fmtTime(item.created_at)));
      tr.appendChild(el('td', fmtTime(item.sent_at)));

      var ops = el('td', null, 'ops');
      ops.appendChild(button('详情', 'btn small', function () {
        openDetail(item);
      }));
      if (item.status === 'failed') {
        ops.appendChild(button('重发', 'btn small', function () {
          retryEmail(item);
        }));
      }
      tr.appendChild(ops);
      tbody.appendChild(tr);
    });
  }

  function updatePager() {
    var info = $('#emails-pageinfo');
    if (info) {
      info.textContent = '第 ' + state.emails.page + ' / ' + state.emails.pages +
        ' 页 · 共 ' + state.emails.total + ' 条';
    }
    var prev = $('#emails-prev');
    var next = $('#emails-next');
    if (prev) {
      prev.disabled = state.emails.page <= 1;
    }
    if (next) {
      next.disabled = state.emails.page >= state.emails.pages;
    }
  }

  function retryEmail(item) {
    if (!confirm('确认重新投递邮件 #' + item.id + '？仅 status=failed 可重发。')) {
      return;
    }
    api('POST', '/api/emails/' + item.id + '/retry').then(function (data) {
      toast('已重新入队：#' + data.id + ' status=' + data.status);
      return loadEmails();
    }).catch(function (err) {
      toast(err.message, 'error');
    });
  }

  function openDetail(item) {
    var dialog = $('#detail-dialog');
    var meta = $('#detail-meta');
    var frame = $('#detail-body');
    if (!dialog || !meta || !frame) {
      return;
    }
    meta.textContent = '';
    var pairs = [
      ['ID', item.id],
      ['发件人', item.from_addr],
      ['收件人', item.to_addr],
      ['主题', item.subject],
      ['状态', item.status],
      ['处理节点', item.worker_host || '—'],
      ['最近错误', item.last_error || '—'],
      ['创建时间', fmtTime(item.created_at)],
      ['发送时间', fmtTime(item.sent_at)]
    ];
    pairs.forEach(function (pair) {
      meta.appendChild(el('dt', pair[0]));
      meta.appendChild(el('dd', pair[1]));
    });
    // 正文必须放入 sandbox iframe，禁止用 innerHTML 直接渲染
    frame.srcdoc = item.body || '';
    try {
      dialog.showModal();
    } catch (err) {
      dialog.setAttribute('open', '');
    }
  }

  // ---------------- 概览 ----------------

  function loadStats() {
    return api('GET', '/api/stats').then(function (data) {
      var grid = $('#stats-grid');
      if (!grid) {
        return;
      }
      grid.textContent = '';
      var cards = [
        ['邮件总数', data.total],
        ['排队中 queued', data.queued],
        ['已发送 sent', data.sent],
        ['失败 failed', data.failed],
        ['发件箱', data.senders],
        ['活跃订阅者', data.active_subscribers]
      ];
      cards.forEach(function (card) {
        var box = el('div', null, 'stat');
        box.appendChild(el('div', card[0], 'label'));
        box.appendChild(el('div', card[1], 'value'));
        grid.appendChild(box);
      });
      var host = $('#stats-host');
      if (host) {
        host.textContent = '响应节点：' + (data.hostname || '—');
      }
    }).catch(function (err) {
      var grid = $('#stats-grid');
      if (grid) {
        grid.textContent = '';
        grid.appendChild(el('div', err.message, 'result err'));
      }
    });
  }

  // ---------------- 标签页与初始化 ----------------

  function loadTab(name) {
    if (name === 'senders') {
      loadSenders();
    } else if (name === 'subscribers') {
      loadSubscribers();
    } else if (name === 'templates') {
      loadTemplates();
    } else if (name === 'send' || name === 'broadcast') {
      loadSenders();
      loadTemplates();
    } else if (name === 'emails') {
      state.emails.page = 1;
      loadEmails(1);
    } else if (name === 'stats') {
      loadStats();
    }
  }

  function switchTab(name) {
    document.querySelectorAll('#tabs button[data-tab]').forEach(function (btn) {
      btn.classList.toggle('active', btn.dataset.tab === name);
    });
    document.querySelectorAll('main > section').forEach(function (section) {
      section.hidden = section.id !== 'tab-' + name;
    });
    loadTab(name);
  }

  function initKey() {
    var input = $('#api-key');
    if (!input) {
      return;
    }
    input.value = apiKey();
    input.addEventListener('change', function () {
      var value = input.value.trim();
      try {
        if (value) {
          localStorage.setItem(KEY_STORAGE, value);
        } else {
          localStorage.removeItem(KEY_STORAGE);
        }
      } catch (err) {
        // 隐私模式下 localStorage 不可用，本次会话内仍可正常请求
      }
      toast(value ? 'API Key 已保存到本机' : 'API Key 已清空');
      refreshHealth();
      var active = document.querySelector('#tabs button.active');
      if (active) {
        loadTab(active.dataset.tab);
      }
    });
  }

  function bindEvents() {
    $('#tabs').addEventListener('click', function (event) {
      var btn = event.target.closest('button[data-tab]');
      if (btn) {
        switchTab(btn.dataset.tab);
      }
    });

    $('#sender-form').addEventListener('submit', submitSender);
    $('#sender-form').addEventListener('change', function (event) {
      if (event.target.name === 'mode') {
        syncSenderMode();
      }
    });
    $('#senders-refresh').addEventListener('click', loadSenders);

    $('#sub-filter').addEventListener('submit', function (event) {
      event.preventDefault();
      loadSubscribers();
    });
    $('#sub-add-form').addEventListener('submit', submitSubscriber);
    $('#subscribers-refresh').addEventListener('click', loadSubscribers);

    $('#template-form').addEventListener('submit', submitTemplate);
    $('#templates-refresh').addEventListener('click', loadTemplates);

    $('#send-form').addEventListener('submit', submitSend);
    $('#broadcast-form').addEventListener('submit', submitBroadcast);

    document.querySelectorAll('button[data-fill-template]').forEach(function (btn) {
      btn.addEventListener('click', function () {
        var form = btn.closest('form');
        if (form) {
          fillFromTemplate(form);
        }
      });
    });

    $('#email-filter').addEventListener('submit', function (event) {
      event.preventDefault();
      loadEmails(1);
    });
    $('#email-filter').elements.page_size.addEventListener('change', function () {
      loadEmails(1);
    });
    $('#emails-refresh').addEventListener('click', function () {
      loadEmails();
    });
    $('#emails-prev').addEventListener('click', function () {
      if (state.emails.page > 1) {
        loadEmails(state.emails.page - 1);
      }
    });
    $('#emails-next').addEventListener('click', function () {
      if (state.emails.page < state.emails.pages) {
        loadEmails(state.emails.page + 1);
      }
    });

    $('#stats-refresh').addEventListener('click', loadStats);

    var closeBtn = document.querySelector('[data-close-dialog]');
    if (closeBtn) {
      closeBtn.addEventListener('click', function () {
        var dialog = $('#detail-dialog');
        if (!dialog) {
          return;
        }
        try {
          dialog.close();
        } catch (err) {
          dialog.removeAttribute('open');
        }
      });
    }
  }

  document.addEventListener('DOMContentLoaded', function () {
    initKey();
    bindEvents();
    syncSenderMode();
    refreshHealth();
    setInterval(refreshHealth, 15000);
    switchTab('senders');
  });
}());
