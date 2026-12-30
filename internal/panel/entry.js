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
      '<div class="entry-default-note">默认域只影响未绑定域的入口密钥/请求；入口密钥显式绑域、路径前缀与 X-Realm / ?realm= 优先于默认域。</div>' +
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

  function bindRootEvents() {
    if (typeof document === 'undefined') return;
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
  }

  function onPanelStart() {
    // app.js start() 在获得有效管理密钥后调用：刷新入口概览（含首次密钥门通过后的补拉）。
    refreshGatewayOverview(true).catch(function () {});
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
