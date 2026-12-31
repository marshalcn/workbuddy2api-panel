/* entry.js — 入口化前端逻辑（#12 双域卡片与默认域控制台；随后扩展全局域视图/密钥/归属 UI）。
 * 独立嵌入脚本，同源加载（严格 CSP 无需 inline）；通过 window.WB2AEntry 暴露状态与钩子，
 * app.js 只保留少量启动/刷新适配点。所有写操作只调用 /panel/api/gateway/* 管理 API。 */
(function (root) {
  'use strict';

  var LS_REALM = 'wb2a.realm';
  var LS_KEY = 'wb2api.key';
  var REALM_CN = 'cn';
  var REALM_GLOBAL = 'global';
  var ALLOW_ALL = true;

  function normalizeRealm(raw, allowAll) {
    var s = String(raw == null ? '' : raw).trim().toLowerCase();
    if (s === 'intl') s = REALM_GLOBAL;
    if (s === 'global') return REALM_GLOBAL;
    if (s === 'cn') return REALM_CN;
    if (allowAll && (s === 'all' || s === '')) return 'all';
    return '';
  }

  function realmLabel(realm) {
    var r = normalizeRealm(realm, false);
    if (r === REALM_CN) return '国内版 CN';
    if (r === REALM_GLOBAL) return '国际版 Global';
    return '全部';
  }

  function escapeHTML(s) {
    return String(s == null ? '' : s)
      .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
  }

  function fmtNum(n) {
    var v = Number(n);
    if (!isFinite(v)) return '0';
    return v.toLocaleString('zh-CN');
  }

  function queryParam(search, name) {
    var raw = String(search || '').replace(/^\?/, '');
    if (!raw) return null;
    var parts = raw.split('&');
    for (var i = 0; i < parts.length; i++) {
      var kv = parts[i].split('=');
      var k = '';
      try { k = decodeURIComponent(kv[0] || ''); } catch (e) { k = kv[0] || ''; }
      if (k !== name) continue;
      var v = kv.slice(1).join('=');
      try { return decodeURIComponent(v.replace(/\+/g, ' ')); } catch (e2) { return v; }
    }
    return null;
  }

  function getURLRealm() {
    try {
      var raw = queryParam(root.location && root.location.search, 'realm');
      if (raw == null) return '';
      var r = normalizeRealm(raw, ALLOW_ALL);
      return r || '';
    } catch (e) { return ''; }
  }

  function getStoredRealm() {
    try {
      var r = normalizeRealm(root.localStorage && root.localStorage.getItem(LS_REALM), ALLOW_ALL);
      return r || '';
    } catch (e) { return ''; }
  }

  function writeURLRealm(realm) {
    try {
      if (!root.history || typeof root.history.replaceState !== 'function') return;
      var loc = root.location || {};
      var path = loc.pathname || '/panel/';
      var hash = loc.hash || '';
      var raw = String(loc.search || '').replace(/^\?/, '');
      var kept = [];
      if (raw) {
        var parts = raw.split('&');
        for (var i = 0; i < parts.length; i++) {
          if (!parts[i]) continue;
          var k = parts[i].split('=')[0];
          var decoded = k;
          try { decoded = decodeURIComponent(k); } catch (e) { decoded = k; }
          if (decoded === 'realm') continue;
          kept.push(parts[i]);
        }
      }
      if (realm && realm !== 'all') kept.push('realm=' + encodeURIComponent(realm));
      var search = kept.length ? '?' + kept.join('&') : '';
      root.history.replaceState(null, '', path + search + hash);
    } catch (e) { /* URL 更新失败不影响状态 */ }
  }

  function storeRealm(realm) {
    try {
      if (root.localStorage) {
        if (!realm || realm === 'all') root.localStorage.removeItem(LS_REALM);
        else root.localStorage.setItem(LS_REALM, realm);
      }
    } catch (e) { /* 隐私模式 */ }
  }

  var currentRealm = getURLRealm() || getStoredRealm() || 'all';
  if (getURLRealm()) storeRealm(currentRealm);

  var overview = null;
  var overviewError = '';
  var switchingDefault = false;
  var loadingOverview = false;
  var listeners = [];

  function listenerSet() {
    var out = [];
    for (var i = 0; i < listeners.length; i++) out.push(listeners[i]);
    return out;
  }

  function emit(name, detail) {
    var list = listenerSet();
    for (var i = 0; i < list.length; i++) {
      try { list[i](name, detail); } catch (e) { /* 单个监听器失败不影响其它 */ }
    }
    try {
      if (typeof root.dispatchEvent === 'function' && typeof root.CustomEvent === 'function') {
        root.dispatchEvent(new root.CustomEvent('wb2a:' + name, { detail: detail || {} }));
      }
    } catch (e) { /* 非浏览器环境 */ }
  }

  function onChange(fn) {
    if (typeof fn !== 'function') return function () {};
    listeners.push(fn);
    return function () {
      var i = listeners.indexOf(fn);
      if (i >= 0) listeners.splice(i, 1);
    };
  }

  function getCurrentRealm() { return currentRealm; }

  function setCurrentRealm(raw, opts) {
    var realm = normalizeRealm(raw, ALLOW_ALL) || 'all';
    var o = opts || {};
    var changed = realm !== currentRealm;
    currentRealm = realm;
    storeRealm(realm);
    if (!o.skipURL) writeURLRealm(realm);
    if (changed || o.force) {
      renderGatewayUI();
      try {
        if (typeof root.applyEntryRealmView === 'function') root.applyEntryRealmView(realm, { initial: false });
      } catch (e) { /* 页面同步失败不阻塞域状态 */ }
      if (typeof document !== 'undefined' && document.getElementById('entryModelRulesBox')) {
        refreshEntryModelRules(true).catch(function () {});
      }
      emit('realm-change', { realm: realm });
    }
    return realm;
  }

  function realmData(data, realm) {
    if (!data) return {};
    if (data.realms && data.realms[realm]) return data.realms[realm];
    if (data[realm]) return data[realm];
    return {};
  }

  function defaultRealmOf(data) {
    var r = normalizeRealm(data && (data.default_realm || data.realm), false);
    return r || REALM_CN;
  }

  function gatewayRealmHTML(data, realm, current) {
    var info = realmData(data, realm);
    var isDefault = !!(info.default || defaultRealmOf(data) === realm);
    var isCurrent = current === realm;
    var cls = 'entry-realm-card entry-realm-' + realm + (isDefault ? ' is-default' : '') + (isCurrent ? ' is-current' : '');
    var avail = fmtNum(info.available_credits || 0);
    var total = fmtNum(info.total_credits || 0);
    var enabled = Number(info.enabled_accounts || 0);
    var totalAcc = Number(info.total_accounts || 0);
    var bound = Number(info.bound_keys || 0);
    var unlimited = Number(info.unlimited_accounts || 0);
    var badges = '';
    if (isDefault) badges += '<span class="entry-badge entry-badge-default" data-entry-badge="default">默认域</span>';
    if (isCurrent) badges += '<span class="entry-badge entry-badge-current" data-entry-badge="current">当前视图</span>';
    return '<button type="button" class="' + cls + '" data-entry-realm="' + realm + '" aria-pressed="' + (isCurrent ? 'true' : 'false') + '" title="切换当前视图到' + escapeHTML(realmLabel(realm)) + '">' +
      '<span class="entry-rc-top"><span class="entry-rc-name">' + escapeHTML(realmLabel(realm)) + '</span>' +
      '<span class="entry-rc-badges">' + badges + '</span></span>' +
      '<span class="entry-rc-credit"><b data-entry-available="' + realm + '">可用 ' + avail + '</b><span data-entry-total="' + realm + '">总积分 ' + total + '</span></span>' +
      '<span class="entry-rc-meta"><span data-entry-accounts="' + realm + '">账号 启用 ' + enabled + ' / 总 ' + totalAcc + '</span>' +
      (unlimited > 0 ? '<span>含 ' + unlimited + ' 不限量</span>' : '') + '</span>' +
      '<span class="entry-rc-meta"><span data-entry-bound-keys="' + realm + '">绑定密钥 ' + bound + '</span></span>' +
      '</button>';
  }

  function gatewayCardsHTML(data, current) {
    return '<div class="entry-realm-cards" data-entry-cards>' +
      gatewayRealmHTML(data, REALM_CN, current) + gatewayRealmHTML(data, REALM_GLOBAL, current) + '</div>';
  }

  function defaultControlHTML(data) {
    var d = defaultRealmOf(data);
    var target = d === REALM_CN ? REALM_GLOBAL : REALM_CN;
    var effective = data ? Number(data.effective_keys || 0) : 0;
    var unbound = data ? Number(data.unbound_keys || 0) : 0;
    var err = overviewError ? '<div class="entry-error" role="alert">' + escapeHTML(overviewError) + '</div>' : '';
    return '<div class="entry-default-card" data-entry-default-card>' +
      '<div class="entry-default-main">' +
      '<div class="entry-default-title"><span class="entry-default-label">当前默认域</span>' +
      '<strong data-entry-default-realm="' + d + '">' + escapeHTML(realmLabel(d)) + '</strong></div>' +
      '<div class="entry-default-stats"><span>生效密钥 <b data-entry-effective-keys>' + fmtNum(effective) + '</b></span>' +
      '<span>未绑定密钥 <b data-entry-unbound-keys>' + fmtNum(unbound) + '</b></span></div>' +
      '<button type="button" class="xs primary" id="entryDefaultSwitch" data-entry-switch="' + target + '"' +
      (switchingDefault ? ' disabled' : '') + '>' + (switchingDefault ? '切换中…' : '切换默认域为 ' + escapeHTML(realmLabel(target))) + '</button>' +
      '</div>' +
      '<div class="entry-default-note">默认域只影响未绑定域的入口密钥/请求；入口密钥显式绑域优先（绑定后忽略 X-Realm / ?realm=），未绑定密钥时才看 X-Realm / ?realm= 再落到默认域。</div>' +
      err + '</div>';
  }

  function gatewayOverviewHTML(data, current) {
    if (!data) {
      return '<div class="entry-loading" data-entry-loading>' + (overviewError ? '<span class="entry-error" role="alert">' + escapeHTML(overviewError) + '</span>' : '读取网关分域概览中…') + '</div>';
    }
    return gatewayCardsHTML(data, current) + defaultControlHTML(data);
  }

  function renderGatewayUI() {
    if (typeof document === 'undefined') return;
    var cards = document.getElementById('entryRealmCards');
    var def = document.getElementById('entryDefaultCard');
    if (cards) cards.innerHTML = overview ? gatewayCardsHTML(overview, currentRealm) : gatewayOverviewHTML(null, currentRealm);
    if (def) def.innerHTML = overview ? defaultControlHTML(overview) : (overviewError ? '<div class="entry-error" role="alert">' + escapeHTML(overviewError) + '</div>' : '<div class="entry-loading">读取网关默认域…</div>');
    var badge = document.getElementById('entryCurrentRealmBadge');
    if (badge) badge.textContent = '当前视图：' + realmLabel(currentRealm);
    var toolbar = document.getElementById('entryRealmSwitch');
    if (toolbar) {
      var btns = toolbar.querySelectorAll('[data-entry-realm]');
      for (var i = 0; i < btns.length; i++) {
        var r = btns[i].getAttribute('data-entry-realm');
        btns[i].classList.toggle('on', currentRealm === r);
      }
    }
  }

  function entryApi(path, opts) {
    if (typeof root.api === 'function') return root.api(path, opts);
    // 兜底：entry.js 可在 app.js 之前完成加载；正常路径仍走同源 api()。
    var headers = Object.assign({}, (opts && opts.headers) || {});
    var key = '';
    try { key = root.localStorage ? (root.localStorage.getItem(LS_KEY) || '') : ''; } catch (e) { key = ''; }
    if (key) headers['Authorization'] = 'Bearer ' + key;
    if (opts && opts.body) headers['Content-Type'] = 'application/json';
    return root.fetch('api/' + path, Object.assign({}, opts || {}, { headers: headers })).then(function (r) {
      if (r.status === 401) {
        if (typeof root.openKey === 'function') root.openKey();
        var e = new Error('密钥无效或未填写'); e.status = 401; throw e;
      }
      return r.json().catch(function () { return {}; }).then(function (d) {
        if (!r.ok) { var err = new Error(d.error || ('HTTP ' + r.status)); err.status = r.status; throw err; }
        return d;
      });
    });
  }

  function notify(msg, cls) {
    if (typeof root.toast === 'function') { root.toast(msg, cls); return; }
    if (cls === 'err' && root.console && root.console.warn) root.console.warn('[entry] ' + msg);
  }

  function refreshGatewayOverview(quiet) {
    if (loadingOverview) return Promise.resolve(overview);
    loadingOverview = true;
    return Promise.resolve()
      .then(function () { return entryApi('gateway/overview'); })
      .then(function (d) {
        overview = d || {};
        overviewError = '';
        renderGatewayUI();
        return overview;
      })
      .catch(function (e) {
        overviewError = (e && e.message) ? e.message : '读取分域概览失败';
        renderGatewayUI();
        if (!quiet) notify('读取网关概览失败：' + overviewError, 'err');
        throw e;
      })
      .finally(function () { loadingOverview = false; });
  }

  function applyDefaultSwitchResult(resp, target) {
    var next = resp && typeof resp === 'object' ? resp : {};
    if (next.cn && next.global) {
      overview = next;
    } else if (overview) {
      overview = Object.assign({}, overview, { default_realm: target });
      var cn = realmData(overview, REALM_CN);
      var gl = realmData(overview, REALM_GLOBAL);
      if (overview.realms) {
        if (overview.realms.cn) overview.realms.cn = Object.assign({}, overview.realms.cn, { default: target === REALM_CN });
        if (overview.realms.global) overview.realms.global = Object.assign({}, overview.realms.global, { default: target === REALM_GLOBAL });
      }
      if (overview.cn) overview.cn = Object.assign({}, overview.cn, { default: target === REALM_CN });
      if (overview.global) overview.global = Object.assign({}, overview.global, { default: target === REALM_GLOBAL });
      void cn; void gl;
    }
    overviewError = '';
  }

  function switchDefaultRealm(target) {
    var next = normalizeRealm(target, false);
    if (!next) return Promise.reject(new Error('无效的默认域'));
    if (switchingDefault) return Promise.resolve(false);
    var msg = '确认将网关默认域切换为「' + realmLabel(next) + '」？切换后未绑定域的入口密钥与默认请求立即生效。';
    if (typeof root.confirm === 'function' && !root.confirm(msg)) return Promise.resolve(false);
    switchingDefault = true;
    renderGatewayUI();
    return Promise.resolve()
      .then(function () {
        return entryApi('gateway/default_realm', { method: 'POST', body: JSON.stringify({ realm: next }) });
      })
      .then(function (resp) {
        applyDefaultSwitchResult(resp, next);
        switchingDefault = false;
        renderGatewayUI();
        notify('默认域已切换为 ' + realmLabel(next), 'ok');
        emit('default-realm-change', { realm: next });
        return true;
      })
      .catch(function (e) {
        switchingDefault = false;
        overviewError = '';
        // 失败：保留旧 overview 与原默认域标记，仅提示错误。
        renderGatewayUI();
        notify('切换默认域失败：' + ((e && e.message) || e), 'err');
        throw e;
      });
  }


  /* ── 入口密钥管理（#14）──────────────────────────────────────────────
     列表默认只渲染 masked/key_masked，绝不把密钥原文写进 DOM 属性/日志；
     reveal/copy 才显式向 /gateway/keys/{id}/reveal 取明文（只保存在页面内存
     revealedKeys 中，隐藏/删除/刷新即清除）。管理密钥行只读、无删除/编辑入口。 */
  var keysPayload = null;
  var keysError = '';
  var keysLoaded = false;
  var keysLoading = false;
  var revealedKeys = Object.create(null);
  var keyVerifyResults = Object.create(null);
  var editingKeyID = null;
  var keyFormOpen = false;
  var keyFormBusy = false;
  var createdPlaintexts = [];

  function entryKeyEntries(data) {
    if (!data) return [];
    if (Array.isArray(data.entry_keys)) return data.entry_keys.slice();
    var list = Array.isArray(data.keys) ? data.keys : [];
    return list.filter(function (k) { return k && !k.is_admin && !k.admin; });
  }

  function entryAdminKey(data) {
    if (!data) return null;
    if (data.admin_key) return data.admin_key;
    if (data.management_key) return data.management_key;
    var list = Array.isArray(data.keys) ? data.keys : [];
    for (var i = 0; i < list.length; i++) if (list[i] && (list[i].is_admin || list[i].admin)) return list[i];
    return null;
  }

  function entryKeyRealmText(k) {
    var r = normalizeRealm(k && k.realm, false);
    return r ? realmLabel(r) : '跟随默认域';
  }

  function entryKeyLimitsText(k) {
    var models = Array.isArray(k.models) ? k.models : [];
    var accounts = Array.isArray(k.accounts) ? k.accounts : [];
    var max = Number(k.max_concurrent || 0);
    var daily = Number(k.daily_credit_limit || 0);
    return '<div class="entry-key-limits">' +
      '<div><b>模型：</b>' + (models.length ? models.map(escapeHTML).join(', ') : '不限') + '</div>' +
      '<div><b>账号：</b>' + (accounts.length ? accounts.map(escapeHTML).join(', ') : '不限') + '</div>' +
      '<div><b>并发：</b>' + (max > 0 ? fmtNum(max) : '不限') + ' · <b>每日 credit：</b>' + (daily > 0 ? String(daily) : '不限') + '</div>' +
      '</div>';
  }

  function entryKeyVerifyResult(k) {
    if (!k || !k.id) return null;
    if (Object.prototype.hasOwnProperty.call(keyVerifyResults, k.id)) return keyVerifyResults[k.id];
    if (k.verify && typeof k.verify === 'object') return k.verify;
    return null;
  }

  function entryKeyRealmSourceLabel(src) {
    if (src === 'key') return '密钥绑定域';
    if (src === 'explicit') return '显式声明';
    if (src === 'default') return '网关默认域';
    if (src === 'fallback') return '兜底域';
    return src ? String(src) : '';
  }

  function entryKeyVerifyHTML(k) {
    var id = escapeHTML(k.id);
    var r = entryKeyVerifyResult(k);
    if (!r) {
      return '<div class="entry-key-verify" data-key-verify="' + id + '">校验：未校验</div>';
    }
    if (r.effective) {
      var realm = r.effective_realm ? realmLabel(r.effective_realm) : '';
      var src = entryKeyRealmSourceLabel(r.realm_source);
      var text = '已生效' + (realm ? ' · 实际落域 ' + realm : '') + (src ? '（' + src + '）' : '');
      return '<div class="entry-key-verify ok" data-key-verify="' + id + '" data-key-verify-effective="1">' + escapeHTML(text) + '</div>';
    }
    var reason = r.reason || '未在当前运行期配置中生效';
    return '<div class="entry-key-verify err" data-key-verify="' + id + '" data-key-verify-effective="0">' + escapeHTML('未生效：' + reason) + '</div>';
  }

  function entryKeyActionsHTML(k) {
    var id = escapeHTML(k.id);
    var revealed = Object.prototype.hasOwnProperty.call(revealedKeys, k.id);
    var verified = !!entryKeyVerifyResult(k);
    return '<div class="entry-key-actions">' +
      '<button type="button" class="xs" data-key-act="' + (revealed ? 'hide' : 'reveal') + '" data-key-id="' + id + '">' + (revealed ? '隐藏明文' : '显示明文') + '</button>' +
      '<button type="button" class="xs" data-key-act="copy" data-key-id="' + id + '">复制</button>' +
      '<button type="button" class="xs" data-key-act="verify" data-key-id="' + id + '">' + (verified ? '重新校验' : '校验') + '</button>' +
      '<button type="button" class="xs" data-key-act="edit" data-key-id="' + id + '">编辑</button>' +
      '<button type="button" class="xs" data-key-act="toggle" data-key-id="' + id + '">' + (k.enabled ? '停用' : '启用') + '</button>' +
      '<button type="button" class="xs ghost danger" data-key-act="delete" data-key-id="' + id + '">删除</button>' +
      '</div>';
  }

  function entryRealmSelectHTML(k, isAdmin) {
    var id = escapeHTML((k && k.id) || (isAdmin ? '__admin__' : ''));
    var realm = normalizeRealm(k && k.realm, false) || '';
    function option(value, label) {
      return '<option value="' + value + '"' + (realm === value ? ' selected' : '') + '>' + label + '</option>';
    }
    return '<select class="entry-key-realm-select" data-key-realm-select="1" data-key-realm-id="' + id + '"' +
      ' title="' + (isAdmin ? '管理密钥绑定域（只影响推理落域，不影响管理面权限）' : '绑定域（只影响该密钥的推理落域）') + '">' +
      option('', '跟随默认域') + option('cn', '国内版 CN') + option('global', '国际版 Global') +
      '</select>';
  }

  function rememberCreatedPlaintext(id, name, plaintext) {
    if (!id || !plaintext) return;
    for (var i = 0; i < createdPlaintexts.length; i++) {
      if (createdPlaintexts[i].id === id) {
        createdPlaintexts[i].name = name || createdPlaintexts[i].name;
        createdPlaintexts[i].plaintext = plaintext;
        return;
      }
    }
    createdPlaintexts.push({ id: id, name: name || id, plaintext: plaintext });
  }

  function entryCreatedNoticeHTML() {
    if (!createdPlaintexts.length) return '';
    var rows = createdPlaintexts.map(function (it) {
      var id = escapeHTML(it.id);
      return '<div class="entry-created-row" data-created-key-id="' + id + '">' +
        '<span class="entry-created-name">' + escapeHTML(it.name || it.id) + '</span>' +
        '<code class="entry-created-secret">' + escapeHTML(it.plaintext) + '</code>' +
        '<button type="button" class="xs" data-created-copy="' + id + '">复制</button>' +
        '</div>';
    }).join('');
    return '<div class="entry-created-notice" id="entryKeyCreatedNotice" role="status">' +
      '<div class="entry-created-title"><b>密钥已创建：明文仅显示一次</b>，请立即复制保存；刷新列表或关闭提示后不再展示，且不会写入 localStorage。</div>' +
      rows +
      '<button type="button" class="xs ghost" id="entryKeyCreatedDismiss">我已保存，关闭提示</button>' +
      '</div>';
  }

  function entryKeyRowHTML(k, isAdmin) {
    if (isAdmin) {
      var adminMasked = k.masked || k.key_masked || '';
      return '<tr class="entry-key-admin-row" data-key-id="' + escapeHTML(k.id || '__admin__') + '" data-admin="true">' +
        '<td><div class="entry-key-name">' + escapeHTML(k.name || '管理密钥') + '</div>' +
          '<div class="entry-key-id">' + escapeHTML(k.id || '__admin__') + '</div>' +
          '<div class="entry-key-badges"><span class="entry-badge entry-badge-admin">管理密钥</span><span class="entry-badge entry-badge-disabled">不可删除</span></div>' +
          entryKeyVerifyHTML(k) + '</td>' +
        '<td><code class="entry-key-secret">' + escapeHTML(adminMasked) + '</code>' +
          '<div class="entry-key-id">由配置文件 api_key / WB2A_API_KEY 维护，不可在入口密钥列表修改明文或删除</div></td>' +
        '<td>' + entryRealmSelectHTML(k, true) +
          '<div class="entry-key-limits">管理密钥只影响推理落域，不影响管理面权限；修改绑定域不会改变明文或使旧密钥失效。</div></td>' +
        '<td><span class="entry-badge entry-badge-enabled">启用</span><div class="note">不可删除</div></td>' +
        '</tr>';
    }
    var id = escapeHTML(k.id);
    var revealed = Object.prototype.hasOwnProperty.call(revealedKeys, k.id);
    var masked = k.masked || k.key_masked || '';
    var secretHtml = revealed
      ? '<code class="entry-key-plain" data-entry-plain="' + id + '">' + escapeHTML(revealedKeys[k.id]) + '</code>'
      : '<code class="entry-key-secret" data-entry-masked="' + id + '">' + escapeHTML(masked) + '</code>';
    var statusBadge = k.enabled
      ? '<span class="entry-badge entry-badge-enabled">启用</span>'
      : '<span class="entry-badge entry-badge-disabled">已停用</span>';
    return '<tr data-key-id="' + id + '">' +
      '<td><div class="entry-key-name">' + escapeHTML(k.name || '(未命名密钥)') + '</div>' +
        '<div class="entry-key-id">' + id + '</div>' +
        '<div class="entry-key-badges">' + statusBadge + '</div>' +
        entryKeyVerifyHTML(k) + '</td>' +
      '<td>' + secretHtml + '<div class="entry-key-realm-row"><span class="note">绑定域</span>' + entryRealmSelectHTML(k, false) + '</div></td>' +
      '<td>' + entryKeyLimitsText(k) + '</td>' +
      '<td>' + entryKeyActionsHTML(k) + '</td>' +
      '</tr>';
  }

  function entryKeysHTML(data) {
    if (keysError && !data) {
      return '<div class="entry-error" role="alert">读取入口密钥失败：' + escapeHTML(keysError) + '（点击右上角「刷新」重试）</div>';
    }
    if (!keysLoaded && !data) {
      return '<div class="entry-loading">读取入口密钥中…</div>';
    }
    data = data || {};
    var errBanner = keysError
      ? '<div class="entry-error" role="alert">读取入口密钥失败：' + escapeHTML(keysError) + '（显示上次列表；可点右上角「刷新」重试）</div>'
      : '';
    var entries = entryKeyEntries(data);
    var admin = entryAdminKey(data);
    var deleted = Array.isArray(data.deleted_keys) ? data.deleted_keys : [];
    var rows = '';
    if (admin) rows += entryKeyRowHTML(admin, true);
    rows += entries.map(function (k) { return entryKeyRowHTML(k, false); }).join('');
    if (!rows) {
      rows = '<tr><td colspan="4"><div class="empty"><div class="big">还没有对外 API Key</div>点击右上角「新建对外 API Key」创建第一把；对外 API Key（入口密钥）只能调用推理端点，不能访问管理面板</div></td></tr>';
    }
    var html = errBanner + entryCreatedNoticeHTML() + '<div class="entry-key-list-head">' +
      '<span>对外 API Key ' + entries.length + ' 把</span>' +
      '<span class="note">' + (admin ? '含 1 把管理密钥（统一列表，不按域拆页）' : '尚未配置管理密钥') + '</span>' +
      '</div>' +
      '<div class="tbl-wrap"><table class="acc entry-keys-table">' +
      '<thead><tr><th>名称 / id 与校验</th><th>密钥（默认脱敏）与绑定域</th><th>限制与作用域</th><th>操作</th></tr></thead>' +
      '<tbody id="entryKeyRows">' + rows + '</tbody></table></div>';
    if (deleted.length) {
      html += '<details class="entry-key-deleted"><summary>已软删除密钥（保留身份/名称/域/时间，用于历史归属） · ' + deleted.length + ' 条</summary>' +
        deleted.map(function (d) {
          return '<div class="entry-key-del-row" data-deleted-key-id="' + escapeHTML(d.id || '') + '">' +
            escapeHTML(d.name || '(未命名)') + ' <code>' + escapeHTML(d.id || '') + '</code>' +
            ' · ' + escapeHTML(realmLabel(d.realm || 'all') === '全部' ? '跟随默认域' : realmLabel(d.realm)) +
            (d.created_at ? ' · 创建 ' + escapeHTML(d.created_at) : '') +
            (d.deleted_at ? ' · 删除 ' + escapeHTML(d.deleted_at) : '') + '</div>';
        }).join('') + '</details>';
    }
    return html;
  }

  function dismissCreatedPlaintexts() {
    createdPlaintexts = [];
    renderEntryKeysUI();
  }

  function copyCreatedPlaintext(id) {
    var item = null;
    for (var i = 0; i < createdPlaintexts.length; i++) {
      if (createdPlaintexts[i].id === id) { item = createdPlaintexts[i]; break; }
    }
    if (!item) return Promise.resolve(false);
    return copyText(item.plaintext).then(function () {
      notify('已复制新密钥明文到剪贴板', 'ok');
      return true;
    }).catch(function (e) {
      notify('复制新密钥失败：' + ((e && e.message) || e), 'err');
      return false;
    });
  }

  function renderEntryKeysUI() {
    if (typeof document === 'undefined') return;
    var box = document.getElementById('entryKeysBox');
    if (!box) return;
    var list = document.getElementById('entryKeysList');
    if (list) list.innerHTML = entryKeysHTML(keysPayload);
    var note = document.getElementById('entryKeysNote');
    if (note) {
      if (keysError && !keysPayload) note.textContent = '读取失败';
      else if (keysPayload) note.textContent = entryKeyEntries(keysPayload).length + ' 把对外 API Key' + (entryAdminKey(keysPayload) ? ' + 1 把管理密钥' : '');
      else note.textContent = '读取中…';
    }
    var wrap = document.getElementById('entryKeyFormWrap');
    if (wrap) wrap.hidden = !keyFormOpen;
  }

  function applyKeysPayload(resp) {
    if (resp && typeof resp === 'object' && (Array.isArray(resp.entry_keys) || Array.isArray(resp.keys))) {
      keysPayload = resp;
      keysLoaded = true;
      keysError = '';
      return true;
    }
    return false;
  }

  function refreshGatewayKeys(quiet) {
    if (keysLoading) return Promise.resolve(keysPayload);
    keysLoading = true;
    return Promise.resolve()
      .then(function () { return entryApi('gateway/keys'); })
      .then(function (d) {
        keysPayload = d || {};
        createdPlaintexts = [];
        keyVerifyResults = Object.create(null);
        keysLoaded = true;
        keysError = '';
        renderEntryKeysUI();
        return keysPayload;
      })
      .catch(function (e) {
        keysError = (e && e.message) ? e.message : '读取入口密钥失败';
        renderEntryKeysUI();
        if (!quiet) notify('读取入口密钥失败：' + keysError, 'err');
        throw e;
      })
      .finally(function () { keysLoading = false; });
  }

  function entryKeyByID(id) {
    var entries = entryKeyEntries(keysPayload);
    for (var i = 0; i < entries.length; i++) if (entries[i] && entries[i].id === id) return entries[i];
    return null;
  }

  function splitEntryKeyList(raw) {
    return String(raw == null ? '' : raw).split(/[\s,，;；]+/).map(function (v) { return v.trim(); }).filter(Boolean);
  }

  function showEntryKeyFormError(msg) {
    var err = typeof document !== 'undefined' ? document.getElementById('entryKeyFormError') : null;
    if (err) {
      err.textContent = String(msg || '');
      err.hidden = !msg;
    }
    if (msg && typeof root.toast === 'function') root.toast('保存失败：' + msg, 'err');
  }

  function openEntryKeyForm(key) {
    if (typeof document === 'undefined') return;
    editingKeyID = key && key.id ? key.id : null;
    keyFormOpen = true;
    var wrap = document.getElementById('entryKeyFormWrap');
    if (wrap) wrap.hidden = false;
    var title = document.getElementById('entryKeyFormTitle');
    if (title) title.textContent = editingKeyID ? '编辑对外 API Key' : '新建对外 API Key';
    var manualAdv = document.getElementById('entryKeyManualSecretAdv');
    if (manualAdv) manualAdv.open = false;
    var setVal = function (id, v) { var el = document.getElementById(id); if (el) el.value = v; };
    setVal('entryKeyName', key && key.name ? key.name : '');
    setVal('entryKeySecret', '');
    var secretEl = document.getElementById('entryKeySecret');
    if (secretEl) {
      secretEl.placeholder = editingKeyID ? '留空保持原密钥不变' : '默认留空，由后端随机生成';
      secretEl.type = 'password';
    }
    var hint = document.getElementById('entryKeySecretHint');
    if (hint) hint.textContent = editingKeyID
      ? '留空保持原密钥不变；填写则替换为新的手工指定密钥（至少 8 位、不含空白）。'
      : '默认留空，保存时由后端用加密随机数生成高强度密钥；手工指定时至少 8 位、不含空白。保存成功后明文仅显示一次并可复制。';
    var realmEl = document.getElementById('entryKeyRealm');
    if (realmEl) realmEl.value = normalizeRealm(key && key.realm, false) || '';
    var enabledEl = document.getElementById('entryKeyEnabled');
    if (enabledEl) enabledEl.checked = key ? !!key.enabled : true;
    setVal('entryKeyModels', key && Array.isArray(key.models) ? key.models.join('\n') : '');
    setVal('entryKeyAccounts', key && Array.isArray(key.accounts) ? key.accounts.join('\n') : '');
    setVal('entryKeyMaxConcurrent', String(key && Number(key.max_concurrent || 0) > 0 ? key.max_concurrent : 0));
    setVal('entryKeyDailyLimit', String(key && Number(key.daily_credit_limit || 0) > 0 ? key.daily_credit_limit : 0));
    showEntryKeyFormError('');
    if (typeof secretEl.focus === 'function') { try { secretEl.focus(); } catch (e) {} }
    if (wrap && typeof wrap.scrollIntoView === 'function') { try { wrap.scrollIntoView({ block: 'nearest' }); } catch (e2) {} }
  }

  function closeEntryKeyForm() {
    editingKeyID = null;
    keyFormOpen = false;
    keyFormBusy = false;
    var wrap = typeof document !== 'undefined' ? document.getElementById('entryKeyFormWrap') : null;
    if (wrap) wrap.hidden = true;
    showEntryKeyFormError('');
  }

  function collectEntryKeyForm() {
    var get = function (id) { var el = typeof document !== 'undefined' ? document.getElementById(id) : null; return el ? el.value : ''; };
    var enabledEl = typeof document !== 'undefined' ? document.getElementById('entryKeyEnabled') : null;
    var max = Number(get('entryKeyMaxConcurrent') || 0);
    var daily = Number(get('entryKeyDailyLimit') || 0);
    if (!isFinite(max) || max < 0) { showEntryKeyFormError('最大并发必须是非负数字'); return null; }
    if (!isFinite(daily) || daily < 0) { showEntryKeyFormError('每日 credit 上限必须是非负有限数字'); return null; }
    var realmRaw = String(get('entryKeyRealm') || '').trim();
    var realm = normalizeRealm(realmRaw, false);
    if (realmRaw && !realm) { showEntryKeyFormError('绑定域只支持跟随默认 / 国内版 CN / 国际版 Global'); return null; }
    var body = {
      name: String(get('entryKeyName') || '').trim(),
      realm: realm || '',
      enabled: !!(enabledEl && enabledEl.checked),
      models: splitEntryKeyList(get('entryKeyModels')),
      accounts: splitEntryKeyList(get('entryKeyAccounts')),
      max_concurrent: Math.floor(max),
      daily_credit_limit: daily,
    };
    var secret = String(get('entryKeySecret') || '').trim();
    if (secret) body.key = secret;
    return body;
  }

  function randomEntryKeySecret() {
    var bytes = new Uint8Array(24);
    var c = root.crypto || (typeof crypto !== 'undefined' ? crypto : null);
    if (c && typeof c.getRandomValues === 'function') {
      c.getRandomValues(bytes);
    } else {
      for (var i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256);
    }
    var hex = '';
    for (var j = 0; j < bytes.length; j++) {
      hex += (bytes[j] < 16 ? '0' : '') + bytes[j].toString(16);
    }
    return 'sk-' + hex;
  }

  function fillRandomEntryKeySecret() {
    var secret = randomEntryKeySecret();
    if (typeof document !== 'undefined') {
      var el = document.getElementById('entryKeySecret');
      if (el) { el.value = secret; el.type = 'text'; }
      var hint = document.getElementById('entryKeySecretHint');
      if (hint) hint.textContent = '已随机生成高强度密钥并填入输入框（保存后可在列表查看/复制，明文只保存在当前页面内存）。';
    }
    return secret;
  }

  function verifyGatewayKey(id, quiet) {
    if (!id) return Promise.resolve(null);
    return entryApi('gateway/keys/' + encodeURIComponent(id) + '/verify', { method: 'POST' })
      .then(function (r) {
        if (!r || typeof r.effective !== 'boolean') return null;
        keyVerifyResults[id] = r;
        renderEntryKeysUI();
        if (!quiet) {
          if (r.effective) {
            notify('校验通过：入口密钥已生效（实际落域 ' + realmLabel(r.effective_realm) + '）', 'ok');
          } else {
            notify('校验未通过：' + (r.reason || '入口密钥未生效'), 'err');
          }
        }
        return r;
      })
      .catch(function (e) {
        var msg = (e && e.message) ? e.message : '校验请求失败';
        keyVerifyResults[id] = { effective: false, reason: msg };
        renderEntryKeysUI();
        if (!quiet) notify('校验入口密钥失败：' + msg, 'err');
        return null;
      });
  }

  function createRecommendedEntryKeys() {
    var before = {};
    entryKeyEntries(keysPayload).forEach(function (k) { if (k && k.id) before[k.id] = true; });
    var body = {
      keys: [
        { name: '推荐·国内版 CN', realm: 'cn', enabled: true, models: [], accounts: [], max_concurrent: 0, daily_credit_limit: 0 },
        { name: '推荐·国际版 Global', realm: 'global', enabled: true, models: [], accounts: [], max_concurrent: 0, daily_credit_limit: 0 }
      ]
    };
    return entryApi('gateway/keys', { method: 'POST', body: JSON.stringify(body) })
      .then(function (resp) {
        var applied = applyKeysPayload(resp);
        if (!applied) return refreshGatewayKeys(true).then(function () { return null; });
        var fresh = entryKeyEntries(keysPayload).filter(function (k) { return k && k.id && !before[k.id]; });
        var cnRow = fresh[0] || null;
        var glRow = fresh[1] || null;
        var plaintexts = (resp && resp.plaintexts && typeof resp.plaintexts === 'object') ? resp.plaintexts : {};
        fresh.forEach(function (row) {
          var sec = plaintexts[row.id];
          if (sec) rememberCreatedPlaintext(row.id, row.name || '', String(sec));
        });
        renderEntryKeysUI();
        var ids = [];
        if (cnRow) ids.push(cnRow.id);
        if (glRow) ids.push(glRow.id);
        return Promise.all(ids.map(function (id) { return verifyGatewayKey(id, true); })).then(function () {
          renderEntryKeysUI();
          notify('已推荐生成国内版 + 国际版对外 API Key 并热生效（明文仅显示一次，请及时复制保存）', 'ok');
          emit('keys-change', { id: ids.join(','), action: 'recommend' });
          return ids;
        });
      })
      .catch(function (e) {
        notify('推荐生成对外 API Key 失败：' + ((e && e.message) || e), 'err');
        return null;
      });
  }

  function saveEntryKeyForm() {
    if (keyFormBusy) return Promise.resolve(false);
    var body = collectEntryKeyForm();
    if (!body) return Promise.resolve(false);
    keyFormBusy = true;
    showEntryKeyFormError('');
    var btn = typeof document !== 'undefined' ? document.getElementById('entryKeySave') : null;
    if (btn) btn.disabled = true;
    var id = editingKeyID;
    var pendingSecret = body.key || '';
    var req = id
      ? entryApi('gateway/keys/' + encodeURIComponent(id), { method: 'PATCH', body: JSON.stringify(body) })
      : entryApi('gateway/keys', { method: 'POST', body: JSON.stringify(body) });
    return Promise.resolve(req)
      .then(function (resp) {
        var applied = applyKeysPayload(resp);
        var newID = id || (resp && resp.key && resp.key.id) || '';
        if (id) {
          delete revealedKeys[id];
          if (pendingSecret) revealedKeys[id] = pendingSecret;
        } else if (newID) {
          var createdSecret = (resp && typeof resp.plaintext === 'string' && resp.plaintext) ? resp.plaintext : pendingSecret;
          if (createdSecret) rememberCreatedPlaintext(newID, (resp && resp.key && resp.key.name) || body.name || '', createdSecret);
        }
        closeEntryKeyForm();
        if (!applied) {
          return refreshGatewayKeys(true).then(function () { return newID; });
        }
        renderEntryKeysUI();
        return newID;
      })
      .then(function (verifyID) {
        if (!verifyID) {
          notify(id ? '对外 API Key 已更新并热生效' : '对外 API Key 已创建并热生效（明文仅显示一次）', 'ok');
          emit('keys-change', { id: '', action: id ? 'update' : 'create' });
          return true;
        }
        return verifyGatewayKey(verifyID, true).then(function (vr) {
          renderEntryKeysUI();
          var okMsg = id ? '对外 API Key 已更新并热生效' : '对外 API Key 已创建并热生效';
          if (vr && !vr.effective) okMsg += '（校验未通过：' + (vr.reason || '未生效') + '）';
          else if (!id) okMsg += '（明文仅显示一次，请立即复制保存）';
          else if (pendingSecret) okMsg += '（已显示明文，仅保存在当前页面内存）';
          else okMsg += '（默认脱敏，点击「显示明文」查看）';
          notify(okMsg, (vr && !vr.effective) ? 'err' : 'ok');
          emit('keys-change', { id: verifyID, action: id ? 'update' : 'create' });
          return true;
        });
      })
      .catch(function (e) {
        showEntryKeyFormError((e && e.message) ? e.message : '保存失败');
        return false;
      })
      .finally(function () {
        keyFormBusy = false;
        if (btn) btn.disabled = false;
      });
  }

  function revealEntryKeySecret(id) {
    return entryApi('gateway/keys/' + encodeURIComponent(id) + '/reveal', { method: 'POST' }).then(function (r) {
      var sec = String((r && (r.key || r.plaintext)) || '');
      if (!sec) throw new Error('服务端未返回密钥明文');
      revealedKeys[id] = sec;
      return sec;
    });
  }

  function toggleRevealEntryKey(id, reveal) {
    if (!reveal) {
      delete revealedKeys[id];
      renderEntryKeysUI();
      return Promise.resolve(true);
    }
    return revealEntryKeySecret(id).then(function () {
      renderEntryKeysUI();
      notify('已显示密钥明文，请勿在公共屏幕或日志中泄露', 'ok');
      return true;
    }).catch(function (e) {
      notify('显示密钥明文失败：' + ((e && e.message) || e), 'err');
      return false;
    });
  }

  function copyText(text) {
    return new Promise(function (resolve, reject) {
      var nav = root.navigator;
      if (nav && nav.clipboard && typeof nav.clipboard.writeText === 'function') {
        try {
          Promise.resolve(nav.clipboard.writeText(text)).then(function () { resolve(true); }, function () { reject(new Error('复制失败')); });
          return;
        } catch (e) { /* 回落 */ }
      }
      try {
        if (typeof document === 'undefined' || !document.createElement) throw new Error('no document');
        var ta = document.createElement('textarea');
        ta.value = text;
        ta.setAttribute('readonly', '');
        ta.style.position = 'fixed';
        ta.style.opacity = '0';
        if (document.body && typeof document.body.appendChild === 'function') document.body.appendChild(ta);
        if (typeof ta.select === 'function') ta.select();
        var ok = typeof document.execCommand === 'function' && document.execCommand('copy');
        if (document.body && typeof document.body.removeChild === 'function') document.body.removeChild(ta);
        if (ok) resolve(true); else reject(new Error('复制失败，请点击「显示明文」后手动复制'));
      } catch (e) {
        reject(new Error('复制失败，请点击「显示明文」后手动复制'));
      }
    });
  }

  function copyEntryKey(id) {
    var p = revealedKeys[id]
      ? Promise.resolve(revealedKeys[id])
      : revealEntryKeySecret(id).then(function (sec) { renderEntryKeysUI(); return sec; });
    return p.then(function (sec) {
      return copyText(sec).then(function () {
        notify('已复制密钥明文到剪贴板', 'ok');
        return true;
      });
    }).catch(function (e) {
      notify('复制密钥失败：' + ((e && e.message) || e), 'err');
      return false;
    });
  }

  function toggleEntryKey(id) {
    var k = entryKeyByID(id);
    if (!k) return Promise.resolve(false);
    var next = !k.enabled;
    return entryApi('gateway/keys/' + encodeURIComponent(id), { method: 'PATCH', body: JSON.stringify({ enabled: next }) })
      .then(function (resp) {
        if (!applyKeysPayload(resp)) return refreshGatewayKeys(true);
        if (!next) delete revealedKeys[id];
        renderEntryKeysUI();
        verifyGatewayKey(id, true);
        notify(next ? '入口密钥已启用并热生效' : '入口密钥已停用并热生效', 'ok');
        emit('keys-change', { id: id, action: next ? 'enable' : 'disable' });
        return true;
      })
      .catch(function (e) {
        notify('切换入口密钥失败：' + ((e && e.message) || e), 'err');
        renderEntryKeysUI();
        return false;
      });
  }

  function changeGatewayKeyRealm(id, rawRealm) {
    id = String(id || '').trim();
    if (!id) return Promise.resolve(false);
    var raw = rawRealm == null ? '' : String(rawRealm).trim();
    var realm = '';
    if (raw) {
      realm = normalizeRealm(raw, false);
      if (!realm) {
        notify('绑定域只支持国内版 CN / 国际版 Global / 跟随默认域', 'err');
        renderEntryKeysUI();
        return Promise.resolve(false);
      }
    }
    var isAdmin = id === '__admin__';
    return entryApi('gateway/keys/' + encodeURIComponent(id), {
      method: 'PATCH',
      body: JSON.stringify({ realm: realm })
    }).then(function (resp) {
      if (!applyKeysPayload(resp)) {
        return refreshGatewayKeys(true).then(function () { renderEntryKeysUI(); return false; });
      }
      renderEntryKeysUI();
      notify((isAdmin ? '管理密钥' : '入口密钥') + '绑定域已更新并热生效', 'ok');
      emit('keys-change', { id: id, action: 'realm', realm: realm });
      return true;
    }).catch(function (e) {
      notify((isAdmin ? '修改管理密钥绑定域失败：' : '修改入口密钥绑定域失败：') + ((e && e.message) || e), 'err');
      renderEntryKeysUI();
      return false;
    });
  }

  function deleteEntryKey(id) {
    var k = entryKeyByID(id);
    var name = k && k.name ? k.name : id;
    var msg = '确认删除入口密钥「' + name + '」？删除为软删除：密钥原文立即抹除且不能再通过鉴权，仅保留身份/名称/域/时间用于历史归属。';
    if (typeof root.confirm === 'function' && !root.confirm(msg)) return Promise.resolve(false);
    return entryApi('gateway/keys/' + encodeURIComponent(id), { method: 'DELETE' })
      .then(function (resp) {
        if (!applyKeysPayload(resp)) return refreshGatewayKeys(true);
        delete revealedKeys[id];
        delete keyVerifyResults[id];
        if (editingKeyID === id) closeEntryKeyForm();
        renderEntryKeysUI();
        notify('入口密钥已软删除（原文已抹除，历史归属保留）', 'ok');
        emit('keys-change', { id: id, action: 'delete' });
        return true;
      })
      .catch(function (e) {
        notify('删除入口密钥失败：' + ((e && e.message) || e), 'err');
        renderEntryKeysUI();
        return false;
      });
  }

  function handleEntryKeyAction(act, id) {
    if (!act || !id) return Promise.resolve(false);
    if (act === 'reveal') return toggleRevealEntryKey(id, true);
    if (act === 'hide') return toggleRevealEntryKey(id, false);
    if (act === 'copy') return copyEntryKey(id);
    if (act === 'verify') return verifyGatewayKey(id, false).then(function (r) { return !!(r && r.effective); });
    if (act === 'edit') {
      var k = entryKeyByID(id);
      if (k) openEntryKeyForm(k);
      return Promise.resolve(true);
    }
    if (act === 'toggle') return toggleEntryKey(id);
    if (act === 'delete') return deleteEntryKey(id);
    return Promise.resolve(false);
  }


  /* ── 当前域模型规则编辑（#15，模型与档位页）────────────────────────────
     通过 /panel/api/model_rules_config?realm= 读取当前域裸名规则；保存提交
     当前域作用域 patch（后端只改当前域精确条目、另一域保持不变，跨域目标 400）。
     同时渲染老配置跨域警告、废弃字段与保存错误；models.bare_realm 只读提示。 */
  var modelRulesData = null;
  var modelRulesRealm = 'cn';
  var modelRulesLoading = false;
  var modelRulesSaving = false;
  var modelRulesError = '';
  var modelRulesWarnings = [];
  var modelRulesDeprecated = [];

  function modelRulesRealmValue() {
    var r = normalizeRealm(currentRealm, false);
    if (r) return r;
    if (overview) {
      var d = normalizeRealm(overview.default_realm, false);
      if (d) return d;
    }
    return REALM_CN;
  }

  function splitModelRuleList(raw) {
    var seen = {};
    var out = [];
    String(raw == null ? '' : raw).split(/[\s,，;；]+/).forEach(function (v) {
      var s = v.trim();
      if (!s || seen[s]) return;
      seen[s] = true;
      out.push(s);
    });
    return out;
  }

  function formatModelRuleList(arr) {
    return Array.isArray(arr) ? arr.join('\n') : '';
  }

  function splitModelMapLines(raw, label) {
    var out = {};
    var lines = String(raw == null ? '' : raw).split(/\r?\n/);
    for (var i = 0; i < lines.length; i++) {
      var line = lines[i].trim();
      if (!line) continue;
      var eq = line.indexOf('=');
      if (eq <= 0) throw new Error(label + '格式错误（第 ' + (i + 1) + ' 行应为 模型=值）：' + line);
      var k = line.slice(0, eq).trim();
      var v = line.slice(eq + 1).trim();
      if (!k || !v) throw new Error(label + '格式错误（第 ' + (i + 1) + ' 行应为 模型=值）：' + line);
      out[k] = v;
    }
    return out;
  }

  function formatModelMapLines(obj) {
    if (!obj || typeof obj !== 'object') return '';
    return Object.keys(obj).sort().map(function (k) { return k + '=' + obj[k]; }).join('\n');
  }

  function splitAliasLines(raw) {
    var seen = {};
    var out = [];
    String(raw == null ? '' : raw).split(/[\n,，]+/).forEach(function (v) {
      var s = v.trim();
      if (!s || seen[s]) return;
      seen[s] = true;
      out.push(s);
    });
    return out;
  }

  function formatRouteLines(routes) {
    if (!Array.isArray(routes)) return '';
    return routes.map(function (rt) {
      if (!rt) return '';
      return String(rt.match || '') + '=' + String(rt.target || '') + (rt.override_catalog ? '|override' : '');
    }).filter(Boolean).join('\n');
  }

  function parseRouteLines(raw) {
    var out = [];
    var lines = String(raw == null ? '' : raw).split(/\r?\n/);
    for (var i = 0; i < lines.length; i++) {
      var line = lines[i].trim();
      if (!line) continue;
      var eq = line.indexOf('=');
      if (eq <= 0) throw new Error('路由格式错误（第 ' + (i + 1) + ' 行应为 match=target[|override]）：' + line);
      var match = line.slice(0, eq).trim();
      var rest = line.slice(eq + 1).trim();
      var override = false;
      var pipe = rest.lastIndexOf('|');
      if (pipe >= 0) {
        var flag = rest.slice(pipe + 1).trim().toLowerCase();
        if (flag === 'override' || flag === 'override_catalog') { override = true; rest = rest.slice(0, pipe).trim(); }
      }
      if (!match || !rest) throw new Error('路由格式错误（第 ' + (i + 1) + ' 行缺少 match 或 target）：' + line);
      var route = { match: match, target: rest };
      if (override) route.override_catalog = true;
      out.push(route);
    }
    return out;
  }

  function setModelRuleField(id, value) {
    if (typeof document === 'undefined') return;
    var el = document.getElementById(id);
    if (el) el.value = value;
  }

  function populateEntryModelRulesFields(rules) {
    rules = rules || {};
    setModelRuleField('entryModelHidden', formatModelRuleList(rules.hidden));
    setModelRuleField('entryModelAllowed', formatModelRuleList(rules.allowed));
    setModelRuleField('entryModelAliases', formatModelRuleList(rules.aliases));
    setModelRuleField('entryModelRoutes', formatRouteLines(rules.routes));
    setModelRuleField('entryModelEffortDefaults', formatModelMapLines(rules.thinking_model_defaults));
    setModelRuleField('entryModelSessionTTL', formatModelMapLines(rules.session_model_ttl));
  }

  function renderEntryModelRulesUI() {
    if (typeof document === 'undefined') return;
    var box = document.getElementById('entryModelRulesBox');
    if (!box) return;
    var realmEl = document.getElementById('entryModelRulesRealm');
    if (realmEl) {
      realmEl.textContent = '当前域：' + realmLabel(modelRulesRealm) +
        (normalizeRealm(currentRealm, false) ? '' : '（按网关默认域编辑）');
    }
    var note = document.getElementById('entryModelRulesNote');
    if (note) {
      if (modelRulesError && !modelRulesData) note.textContent = '读取失败';
      else if (modelRulesData) note.textContent = '按当前域作用域 · 保存只修改本域';
      else note.textContent = '读取中…';
    }
    var warn = document.getElementById('entryModelRulesWarnings');
    if (warn) {
      var warns = (Array.isArray(modelRulesWarnings) ? modelRulesWarnings : []).slice();
      var deps = Array.isArray(modelRulesDeprecated) ? modelRulesDeprecated.slice() : [];
      if (warns.length || deps.length) {
        var items = [];
        for (var i = 0; i < warns.length; i++) items.push('<li>' + escapeHTML(warns[i]) + '</li>');
        // deprecated_fields 中除 bare_realm 的普通提示：保留展示，便于运维清理。
        for (var j = 0; j < deps.length; j++) {
          if (String(deps[j]).indexOf('bare_realm') >= 0) continue;
          items.push('<li>废弃字段：' + escapeHTML(deps[j]) + '</li>');
        }
        warn.innerHTML = '<b>老配置跨域规则警告 / 废弃字段（请按当前域修正后保存）：</b>' +
          (items.length ? '<ul>' + items.join('') + '</ul>' : '');
        warn.hidden = false;
      } else {
        warn.innerHTML = '';
        warn.hidden = true;
      }
    }
    var err = document.getElementById('entryModelRulesError');
    if (err) {
      err.textContent = modelRulesError || '';
      err.hidden = !modelRulesError;
    }
    var saveBtn = document.getElementById('entryModelRulesSave');
    if (saveBtn) saveBtn.disabled = !!modelRulesSaving;
    var refreshBtn = document.getElementById('entryModelRulesRefresh');
    if (refreshBtn) refreshBtn.disabled = !!modelRulesLoading;
  }

  function refreshEntryModelRules(quiet) {
    if (modelRulesLoading) return Promise.resolve(modelRulesData);
    modelRulesRealm = modelRulesRealmValue();
    modelRulesLoading = true;
    renderEntryModelRulesUI();
    return Promise.resolve()
      .then(function () {
        return entryApi('model_rules_config?realm=' + encodeURIComponent(modelRulesRealm));
      })
      .then(function (d) {
        modelRulesData = d || {};
        modelRulesError = '';
        modelRulesWarnings = Array.isArray(d && d.warnings) ? d.warnings.slice() : [];
        modelRulesDeprecated = Array.isArray(d && d.deprecated_fields) ? d.deprecated_fields.slice() : [];
        populateEntryModelRulesFields(d && d.rules);
        renderEntryModelRulesUI();
        return modelRulesData;
      })
      .catch(function (e) {
        modelRulesError = (e && e.message) ? e.message : '读取当前域模型规则失败';
        renderEntryModelRulesUI();
        if (!quiet) notify('读取当前域模型规则失败：' + modelRulesError, 'err');
        throw e;
      })
      .finally(function () {
        modelRulesLoading = false;
        renderEntryModelRulesUI();
      });
  }

  function collectEntryModelRules() {
    var get = function (id) {
      var el = typeof document !== 'undefined' ? document.getElementById(id) : null;
      return el ? el.value : '';
    };
    var realm = modelRulesRealmValue();
    return {
      realm: realm,
      rules: {
        hidden: splitModelRuleList(get('entryModelHidden')),
        allowed: splitModelRuleList(get('entryModelAllowed')),
        aliases: splitAliasLines(get('entryModelAliases')),
        routes: parseRouteLines(get('entryModelRoutes')),
        thinking_model_defaults: splitModelMapLines(get('entryModelEffortDefaults'), '思考档位默认值'),
        session_model_ttl: splitModelMapLines(get('entryModelSessionTTL'), '会话粘性 TTL'),
      },
    };
  }

  function saveEntryModelRules() {
    if (modelRulesSaving) return Promise.resolve(false);
    var body;
    try {
      body = collectEntryModelRules();
    } catch (e) {
      modelRulesError = (e && e.message) ? e.message : '规则格式错误';
      renderEntryModelRulesUI();
      if (root.toast) root.toast('保存失败：' + modelRulesError, 'err');
      return Promise.resolve(false);
    }
    modelRulesSaving = true;
    modelRulesError = '';
    renderEntryModelRulesUI();
    return entryApi('model_rules_config', { method: 'POST', body: JSON.stringify(body) })
      .then(function (resp) {
        modelRulesSaving = false;
        if (resp && typeof resp === 'object') {
          modelRulesData = {
            ok: true,
            realm: resp.realm || body.realm,
            rules: resp.rules || body.rules,
            warnings: modelRulesWarnings,
            deprecated_fields: modelRulesDeprecated,
          };
          populateEntryModelRulesFields(modelRulesData.rules);
        }
        modelRulesError = '';
        renderEntryModelRulesUI();
        // 隐藏列表变化后同步模型页现有行状态（无需额外上游探测）；失败不影响保存成功。
        try {
          if (typeof mdAll !== 'undefined' && Array.isArray(mdAll) && typeof renderModels === 'function') {
            var hiddenSet = {};
            var hs = modelRulesData && modelRulesData.rules && Array.isArray(modelRulesData.rules.hidden)
              ? modelRulesData.rules.hidden : [];
            for (var hi = 0; hi < hs.length; hi++) hiddenSet[hs[hi]] = true;
            for (var mi = 0; mi < mdAll.length; mi++) {
              var mm = mdAll[mi];
              if (!mm) continue;
              if (String(mm._realm || mm.realm || '') !== String(body.realm)) continue;
              mm.hidden = !!hiddenSet[String(mm.id || '')];
            }
            renderModels();
          }
        } catch (e) { /* 页面未加载模型表时忽略 */ }
        notify('已保存当前域模型规则（' + realmLabel(body.realm) + '）并热生效', 'ok');
        emit('model-rules-change', { realm: body.realm });
        return true;
      })
      .catch(function (e) {
        modelRulesSaving = false;
        modelRulesError = (e && e.message) ? e.message : '保存失败';
        renderEntryModelRulesUI();
        if (root.toast) root.toast('保存失败：' + modelRulesError, 'err');
        return false;
      });
  }

  /* ── 视频/3D 任务可见性列表（#18）────────────────────────────────────
     数据源 /panel/api/media_tasks 由后端按当前凭据可见性返回（管理密钥看全部；
     入口密钥只能看到同密钥/同域任务）。界面只展示归属身份（key_id/key_name），
     绝不显示密钥原文；旧任务缺失身份时显式标「未归属/历史」。 */
  var mediaTasksData = null;
  var mediaTasksLoading = false;
  var mediaTasksError = '';

  function mediaTaskRealmText(realm) {
    var r = normalizeRealm(realm, false);
    return r ? realmLabel(r) : '未归属/历史';
  }

  function mediaTaskKeyText(t) {
    var id = String((t && t.key_id) || '').trim();
    if (!id) return '未归属/历史';
    var name = String((t && t.key_name) || '').trim();
    return name || id;
  }

  function mediaTasksHTML(data) {
    if (mediaTasksError && !data) {
      return '<div class="entry-error" role="alert">读取视频/3D 任务失败：' + escapeHTML(mediaTasksError) + '（点击「刷新任务」重试）</div>';
    }
    if (!data) {
      return '<div class="entry-loading">读取视频/3D 任务中…</div>';
    }
    var tasks = Array.isArray(data.tasks) ? data.tasks : [];
    var errBanner = mediaTasksError
      ? '<div class="entry-error" role="alert">刷新失败：' + escapeHTML(mediaTasksError) + '（显示上次结果）</div>'
      : '';
    if (!tasks.length) {
      return errBanner + '<div class="empty"><div class="big">还没有视频 / 3D 任务</div>任务提交成功后会出现在这里；入口密钥只能看到同密钥、同域的任务</div>';
    }
    var rows = tasks.map(function (t) {
      t = t || {};
      var kind = String(t.kind || '') === '3d' ? '3D' : '视频';
      var id = String(t.id || '');
      var realm = String(t.realm || '');
      var keyID = String(t.key_id || '').trim();
      var keyName = mediaTaskKeyText(t);
      var keyHtml = !keyID
        ? '<span class="tag mute">未归属/历史</span>'
        : '<span class="entry-media-task-key" title="key_id: ' + escapeHTML(keyID) + '">' + escapeHTML(keyName) + '</span>' +
          (keyName !== keyID ? '<div class="note">' + escapeHTML(keyID) + '</div>' : '');
      var realmHtml = '<span class="entry-media-task-realm" data-task-realm="' + escapeHTML(realm) + '">' +
        escapeHTML(mediaTaskRealmText(realm)) + '</span>';
      var status = String(t.status || '') || '—';
      var credit = (t.credit_known ? fmtNum(t.credit) + ' 积分' : '—');
      var created = '';
      if (t.created) {
        try {
          var d = new Date(t.created);
          created = isNaN(d.getTime()) ? String(t.created) : d.toLocaleString('zh-CN', { hour12: false });
        } catch (e) { created = String(t.created); }
      } else if (t.created_at) {
        created = String(t.created_at);
      }
      return '<tr data-media-task-id="' + escapeHTML(id) + '" data-media-task-kind="' + escapeHTML(String(t.kind || '')) + '"' +
          ' data-media-task-realm="' + escapeHTML(realm) + '" data-media-task-key-id="' + escapeHTML(keyID) + '">' +
        '<td>' + escapeHTML(kind) + '</td>' +
        '<td class="mono">' + escapeHTML(id) + '</td>' +
        '<td>' + realmHtml + '</td>' +
        '<td class="entry-media-task-key-cell">' + keyHtml + '</td>' +
        '<td class="mono">' + escapeHTML(String(t.model || '—')) + '</td>' +
        '<td>' + escapeHTML(status) + '</td>' +
        '<td class="num">' + escapeHTML(credit) + '</td>' +
        '<td>' + escapeHTML(created || '—') + '</td>' +
        '</tr>';
    }).join('');
    return errBanner + '<div class="tbl-wrap"><table class="acc entry-media-tasks-table"><thead><tr>' +
      '<th>类型</th><th>任务 ID</th><th>域</th><th>密钥</th><th>模型</th><th>状态</th><th class="num">积分</th><th>创建时间</th>' +
      '</tr></thead><tbody>' + rows + '</tbody></table></div>';
  }

  function renderMediaTasksUI() {
    if (typeof document === 'undefined') return;
    var body = document.getElementById('entryMediaTasksBody');
    if (body) body.innerHTML = mediaTasksHTML(mediaTasksData);
    var note = document.getElementById('entryMediaTasksNote');
    if (note) {
      if (mediaTasksError && !mediaTasksData) note.textContent = '读取失败';
      else if (mediaTasksData) {
        var tasks = Array.isArray(mediaTasksData.tasks) ? mediaTasksData.tasks : [];
        var stats = mediaTasksData.stats || {};
        note.textContent = tasks.length + ' 条 · 进行中 ' + Number(stats.pending || 0) + ' 条 · 按当前可见性展示 · 不显示密钥原文';
      } else {
        note.textContent = '读取中…';
      }
    }
  }

  function refreshMediaTasks(quiet) {
    if (mediaTasksLoading) return Promise.resolve(mediaTasksData);
    mediaTasksLoading = true;
    return Promise.resolve()
      .then(function () { return entryApi('media_tasks?limit=50'); })
      .then(function (d) {
        mediaTasksData = d || { tasks: [] };
        mediaTasksError = '';
        renderMediaTasksUI();
        return mediaTasksData;
      })
      .catch(function (e) {
        mediaTasksError = (e && e.message) ? e.message : '读取视频/3D 任务失败';
        renderMediaTasksUI();
        if (!quiet) notify('读取视频/3D 任务失败：' + mediaTasksError, 'err');
        throw e;
      })
      .finally(function () { mediaTasksLoading = false; });
  }

  function bindRootEvents() {
    if (typeof document === 'undefined') return;
    var keysBox = document.getElementById('entryKeysBox');
    var keyForm = document.getElementById('entryKeyForm');
    if (keysBox) {
      keysBox.addEventListener('click', function (ev) {
        var t = ev.target;
        var add = t && t.closest ? t.closest('#entryKeyAdd') : null;
        if (add) { openEntryKeyForm(null); return; }
        var refresh = t && t.closest ? t.closest('#entryKeysRefresh') : null;
        if (refresh) { refreshGatewayKeys(false).catch(function () {}); return; }
        var cancel = t && t.closest ? t.closest('#entryKeyCancel') : null;
        if (cancel) { closeEntryKeyForm(); return; }
        var randomBtn = t && t.closest ? t.closest('#entryKeyRandom') : null;
        if (randomBtn) { fillRandomEntryKeySecret(); return; }
        var recommendBtn = t && t.closest ? t.closest('#entryKeyRecommend') : null;
        if (recommendBtn) { createRecommendedEntryKeys(); return; }
        var createdCopy = t && t.closest ? t.closest('[data-created-copy]') : null;
        if (createdCopy) { copyCreatedPlaintext(createdCopy.getAttribute('data-created-copy')); return; }
        var createdDismiss = t && t.closest ? t.closest('#entryKeyCreatedDismiss') : null;
        if (createdDismiss) { dismissCreatedPlaintexts(); return; }
        var act = t && t.closest ? t.closest('[data-key-act]') : null;
        if (act) {
          var id = act.getAttribute('data-key-id');
          var name = act.getAttribute('data-key-act');
          handleEntryKeyAction(name, id).catch(function () {});
        }
      });
      keysBox.addEventListener('change', function (ev) {
        var sel = ev.target && ev.target.closest ? ev.target.closest('[data-key-realm-select]') : null;
        if (!sel) return;
        var keyID = sel.getAttribute('data-key-realm-id') || sel.getAttribute('data-key-id') || '';
        changeGatewayKeyRealm(keyID, sel.value).catch(function () {});
      });
    }
    if (keyForm) {
      keyForm.addEventListener('submit', function (ev) {
        ev.preventDefault();
        saveEntryKeyForm().catch(function () {});
      });
    }
    var rulesBox = document.getElementById('entryModelRulesBox');
    if (rulesBox) {
      rulesBox.addEventListener('click', function (ev) {
        var t = ev.target;
        var refresh = t && t.closest ? t.closest('#entryModelRulesRefresh') : null;
        if (refresh) { refreshEntryModelRules(false).catch(function () {}); return; }
        var save = t && t.closest ? t.closest('#entryModelRulesSave') : null;
        if (save) { saveEntryModelRules().catch(function () {}); }
      });
    }
    var mediaBox = document.getElementById('entryMediaTasksBox');
    if (mediaBox) {
      mediaBox.addEventListener('click', function (ev) {
        var t = ev.target;
        var refresh = t && t.closest ? t.closest('#entryMediaTasksRefresh') : null;
        if (refresh) { refreshMediaTasks(false).catch(function () {}); }
      });
    }
    var mount = document.getElementById('entryGatewayBox');
    if (!mount) return;
    mount.addEventListener('click', function (ev) {
      var card = ev.target && ev.target.closest ? ev.target.closest('[data-entry-realm]') : null;
      if (card && mount.contains(card)) {
        if (card.id === 'entryRealmSwitch') return;
        var realm = normalizeRealm(card.getAttribute('data-entry-realm'), false);
        if (realm) setCurrentRealm(realm);
        return;
      }
      var sw = ev.target && ev.target.closest ? ev.target.closest('#entryDefaultSwitch') : null;
      if (sw) {
        var target = sw.getAttribute('data-entry-switch');
        switchDefaultRealm(target).catch(function () { /* 已 toast */ });
        return;
      }
      var btn = ev.target && ev.target.closest ? ev.target.closest('#entryOverviewRefresh') : null;
      if (btn) { refreshGatewayOverview(false).catch(function () {}); }
    });
    var toolbar = document.getElementById('entryRealmSwitch');
    if (toolbar) {
      toolbar.addEventListener('click', function (ev) {
        var b = ev.target && ev.target.closest ? ev.target.closest('[data-realm]') : null;
        if (!b) return;
        setCurrentRealm(b.getAttribute('data-realm'));
      });
    }
  }

  function init() {
    bindRootEvents();
    // 顶栏域切换器（由 index.html 提供容器，entry.js 负责渲染/同步标记）。
    var toolbar = typeof document !== 'undefined' ? document.getElementById('entryRealmSwitch') : null;
    if (toolbar && !toolbar.children.length) {
      toolbar.innerHTML = '<button type="button" data-realm="all">全部</button>' +
        '<button type="button" data-realm="cn">国内版 CN</button>' +
        '<button type="button" data-realm="global">国际版 Global</button>';
    }
    renderGatewayUI();
    try {
      if (typeof root.applyEntryRealmView === 'function') root.applyEntryRealmView(currentRealm, { initial: true });
    } catch (e) { /* 初始同步失败不影响后续交互 */ }
    if (typeof document !== 'undefined') {
      if (root.location) root.location.addEventListener && root.location.addEventListener('popstate', function () {
        var urlRealm = getURLRealm() || 'all';
        if (urlRealm !== currentRealm) setCurrentRealm(urlRealm, { skipURL: true, force: true });
      });
      if (typeof root.matchMedia === 'function') { /* 无需额外处理，主题由 CSS 变量驱动 */ }
    }
    refreshGatewayOverview(true).catch(function () {});
    refreshGatewayKeys(true).catch(function () {});
    refreshEntryModelRules(true).catch(function () {});
    if (typeof document !== 'undefined' && document.getElementById('entryMediaTasksBox')) {
      refreshMediaTasks(true).catch(function () {});
    }
    renderEntryKeysUI();
    renderEntryModelRulesUI();
    renderMediaTasksUI();
  }

  function onPanelStart() {
    // app.js start() 在获得有效管理密钥后调用：刷新入口概览（含首次密钥门通过后的补拉）。
    refreshGatewayOverview(true).catch(function () {});
    refreshGatewayKeys(true).catch(function () {});
    refreshEntryModelRules(true).catch(function () {});
    if (typeof document !== 'undefined' && document.getElementById('entryMediaTasksBox')) {
      refreshMediaTasks(true).catch(function () {});
    }
  }

  root.WB2AEntry = {
    LS_REALM: LS_REALM,
    normalizeRealm: normalizeRealm,
    realmLabel: realmLabel,
    getCurrentRealm: getCurrentRealm,
    setCurrentRealm: setCurrentRealm,
    onChange: onChange,
    gatewayRealmHTML: gatewayRealmHTML,
    gatewayCardsHTML: gatewayCardsHTML,
    defaultControlHTML: defaultControlHTML,
    gatewayOverviewHTML: gatewayOverviewHTML,
    getOverview: function () { return overview; },
    refreshGatewayOverview: refreshGatewayOverview,
    switchDefaultRealm: switchDefaultRealm,
    entryKeyRowHTML: entryKeyRowHTML,
    entryKeysHTML: entryKeysHTML,
    changeGatewayKeyRealm: changeGatewayKeyRealm,
    copyCreatedPlaintext: copyCreatedPlaintext,
    dismissCreatedPlaintexts: dismissCreatedPlaintexts,
    getKeys: function () { return keysPayload; },
    refreshGatewayKeys: refreshGatewayKeys,
    openEntryKeyForm: openEntryKeyForm,
    closeEntryKeyForm: closeEntryKeyForm,
    collectEntryKeyForm: collectEntryKeyForm,
    saveEntryKeyForm: saveEntryKeyForm,
    toggleRevealEntryKey: toggleRevealEntryKey,
    copyEntryKey: copyEntryKey,
    toggleEntryKey: toggleEntryKey,
    deleteEntryKey: deleteEntryKey,
    verifyGatewayKey: verifyGatewayKey,
    entryKeyVerifyHTML: entryKeyVerifyHTML,
    randomEntryKeySecret: randomEntryKeySecret,
    fillRandomEntryKeySecret: fillRandomEntryKeySecret,
    createRecommendedEntryKeys: createRecommendedEntryKeys,
    refreshEntryModelRules: refreshEntryModelRules,
    saveEntryModelRules: saveEntryModelRules,
    collectEntryModelRules: collectEntryModelRules,
    parseRouteLines: parseRouteLines,
    formatRouteLines: formatRouteLines,
    getModelRules: function () { return modelRulesData; },
    mediaTasksHTML: mediaTasksHTML,
    renderMediaTasksUI: renderMediaTasksUI,
    refreshMediaTasks: refreshMediaTasks,
    getMediaTasks: function () { return mediaTasksData; },
    onPanelStart: onPanelStart
  };

  if (typeof document !== 'undefined') {
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', init);
    } else {
      init();
    }
  }
})(typeof window !== 'undefined' ? window : globalThis);
