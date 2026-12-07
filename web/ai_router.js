'use strict';
/* Built-in 9Router-style Multi-Account AI Router UI (Claude, Google, Codex, OpenAI, Custom).
   Depends on app.js & pages.js. */

pages['ai-router'] = {
  title: 'AI Router',
  sub: 'Multi-account 9Router gateway — pool Claude, Google Gemini, Codex & OpenAI accounts behind your own API keys',
  mount(v) {
    v.innerHTML = `
      <div class="row" style="margin-bottom:14px;justify-content:space-between;gap:10px">
        <div class="row" style="gap:10px">
          <label class="row" style="cursor:pointer;gap:8px;background:var(--panel);padding:5px 12px;border-radius:20px;box-shadow:var(--shadow)">
            <label class="switch"><input type="checkbox" id="arEnabled"><i></i></label>
            <b id="arStatusLbl" style="font-size:13px">Router Active</b>
          </label>
          <select id="arStrategy" title="Multi-account routing strategy" style="height:30px">
            <option value="priority-rr">Tier Priority + Round-Robin (9Router)</option>
            <option value="round-robin">Round-Robin (All Accounts)</option>
            <option value="least-used">Least Used First</option>
            <option value="fill-first">Fill First (Sequential Failover)</option>
          </select>
        </div>
        <div class="row" style="gap:8px">
          <button class="btn sm" id="arImportLocalBtn" title="Auto-import Claude, Codex &amp; Gemini CLI credentials from this server">${ico('down', 'sm')}Import Local CLIs</button>
          <button class="btn sm" id="arGuideBtn" title="Copy setup snippets for Claude Code, Codex, Cursor &amp; curl">${ico('code', 'sm')}Client Setup</button>
          ${S.ai ? `<a class="btn sm ghost" href="#/ai">${ico('ai', 'sm')}AI Quota</a>` : ''}
          <button class="btn sm primary" id="arRefreshBtn">${ico('refresh', 'sm')}Refresh</button>
        </div>
      </div>

      <div class="grid g4">
        <div class="card stat"><div class="k">Account Pool</div><div class="v ok" id="arKpiAcc">—</div><div class="m-sub" id="arKpiAccSub">—</div></div>
        <div class="card stat"><div class="k">Router API Keys</div><div class="v acc" id="arKpiKey">—</div><div class="m-sub" id="arKpiKeySub">—</div></div>
        <div class="card stat"><div class="k">Routed Requests</div><div class="v" id="arKpiReq">—</div><div class="m-sub" id="arKpiReqSub">—</div></div>
        <div class="card stat"><div class="k">Routed Tokens &amp; Cost</div><div class="v" id="arKpiCost">—</div><div class="m-sub" id="arKpiCostSub">—</div></div>
      </div>

      <div class="card mt" style="padding:12px 18px">
        <div class="row" style="justify-content:space-between;gap:12px">
          <div class="row" style="gap:10px;min-width:0">
            <span class="badge ok">OpenAI /v1</span>
            <code class="mono" id="arEpOpenAI" style="font-weight:700;user-select:all">—</code>
            <button class="btn sm ghost" id="arCopyOpenAI" title="Copy OpenAI-compatible Base URL">Copy</button>
            <span class="dim hide-sm">|</span>
            <span class="badge acc hide-sm">Anthropic /v1/messages</span>
            <code class="mono hide-sm" id="arEpAnt" style="font-weight:700;user-select:all">—</code>
            <button class="btn sm ghost hide-sm" id="arCopyAnt" title="Copy Anthropic Base URL for Claude Code">Copy</button>
          </div>
          <div class="seg" id="arTabs">
            <button type="button" data-tab="accounts" class="on">Accounts <span id="arTabAccCnt"></span></button>
            <button type="button" data-tab="keys">API Keys <span id="arTabKeyCnt"></span></button>
            <button type="button" data-tab="combos">Combos <span id="arTabComboCnt"></span></button>
            <button type="button" data-tab="logs">Logs &amp; Test <span id="arTabLogCnt"></span></button>
          </div>
        </div>
      </div>

      <div id="arPaneAccounts" class="mt">
        <div class="card">
          <div class="card-h">
            <span class="card-t">${ico('server', 'sm')} Upstream Accounts Pool</span>
            <div class="seg" id="arProvFilter">
              <button type="button" data-pf="all" class="on">All</button>
              <button type="button" data-pf="claude">Claude</button>
              <button type="button" data-pf="google">Google</button>
              <button type="button" data-pf="codex">Codex</button>
              <button type="button" data-pf="openai">OpenAI</button>
              <button type="button" data-pf="custom">Custom</button>
            </div>
            <span class="sp"></span>
            <button class="btn sm" id="arClearCdBtn" title="Clear cooldowns &amp; errors on all accounts">Clear Cooldowns</button>
            <button class="btn sm" id="arBulkImportBtn">${ico('up', 'sm')}Bulk / JSON Import</button>
            <button class="btn sm primary" id="arAddAccBtn">${ico('plus', 'sm')}Add Account</button>
          </div>
          <div class="row" id="arQuickConnectBar" style="padding:10px 16px;border-bottom:1px solid var(--line);background:var(--panel-2);gap:8px;flex-wrap:wrap">
            <span class="dim" style="font-size:12px;font-weight:600">Quick OAuth Login:</span>
            <button type="button" class="btn sm" data-quick-oauth="claude">${ico('link', 'sm')}Connect Claude</button>
            <button type="button" class="btn sm" data-quick-oauth="codex">${ico('link', 'sm')}Connect Codex (ChatGPT)</button>
            <button type="button" class="btn sm" data-quick-oauth="google">${ico('link', 'sm')}Connect Google</button>
            <span class="sp"></span>
            <span class="dim" style="font-size:11.5px">Auto-captures <span class="mono">localhost:1455/8085</span> when <span class="mono">contabo-ai-sync</span> runs on Mac</span>
          </div>
          <div class="tbl-wrap">
            <table class="tbl">
              <thead>
                <tr>
                  <th>On</th>
                  <th>Account &amp; Provider</th>
                  <th>Tier</th>
                  <th>Credential / Endpoint</th>
                  <th>Health</th>
                  <th class="num">Requests / Tokens</th>
                  <th class="num">Actions</th>
                </tr>
              </thead>
              <tbody id="arAccBody"><tr><td colspan="7" class="empty">Loading…</td></tr></tbody>
            </table>
          </div>
        </div>
      </div>

      <div id="arPaneKeys" class="mt hidden">
        <div class="card">
          <div class="card-h">
            <span class="card-t">${ico('key', 'sm')} Server API Keys (9Router Access)</span>
            <span class="card-sub">Set custom or generated keys for Claude Code, Codex, Cursor, Cline &amp; apps</span>
            <span class="sp"></span>
            <label class="row" style="cursor:pointer;gap:6px;font-size:13px" title="When enabled, /v1/* requires a valid API key in Authorization: Bearer or x-api-key">
              <label class="switch"><input type="checkbox" id="arRequireKey" checked><i></i></label>
              <span>Require Key</span>
            </label>
            <button class="btn sm primary" id="arAddKeyBtn">${ico('plus', 'sm')}Create / Set API Key</button>
          </div>
          <div class="tbl-wrap">
            <table class="tbl">
              <thead>
                <tr>
                  <th>On</th>
                  <th>Name</th>
                  <th>API Key</th>
                  <th>Access Scope &amp; Limits</th>
                  <th class="num">Usage</th>
                  <th class="num">Actions</th>
                </tr>
              </thead>
              <tbody id="arKeyBody"><tr><td colspan="6" class="empty">Loading…</td></tr></tbody>
            </table>
          </div>
        </div>
      </div>

      <div id="arPaneCombos" class="mt hidden">
        <div class="card">
          <div class="card-h">
            <span class="card-t">${ico('route', 'sm')} Model Combos &amp; Fallback Chains</span>
            <span class="card-sub">Virtual model names that cascade across providers &amp; accounts on 429/errors</span>
            <span class="sp"></span>
            <button class="btn sm primary" id="arAddComboBtn">${ico('plus', 'sm')}New Combo</button>
          </div>
          <div class="tbl-wrap">
            <table class="tbl">
              <thead>
                <tr>
                  <th>Combo Model Name</th>
                  <th>Fallback Target Chain (tried in order)</th>
                  <th>Description</th>
                  <th class="num">Actions</th>
                </tr>
              </thead>
              <tbody id="arComboBody"><tr><td colspan="4" class="empty">Loading…</td></tr></tbody>
            </table>
          </div>
        </div>
      </div>

      <div id="arPaneLogs" class="mt hidden">
        <div class="card">
          <div class="card-h">
            <span class="card-t">${ico('play', 'sm')} Live Router Test Playground</span>
            <span class="card-sub">Send a real test prompt through the routing &amp; failover engine</span>
          </div>
          <form id="arTestForm" class="row" style="gap:10px;align-items:flex-end">
            <label class="field" style="min-width:220px;flex:0 0 240px">
              <span>Model or Combo</span>
              <input id="arTestModel" list="arModelList" class="mono" value="auto" placeholder="auto or claude/claude-sonnet-4-6">
              <datalist id="arModelList"></datalist>
            </label>
            <label class="field" style="flex:1;min-width:260px">
              <span>Prompt</span>
              <input id="arTestPrompt" value="Say hello in one short sentence and tell me your model name." placeholder="Enter test prompt…">
            </label>
            <button class="btn primary" type="submit" id="arTestRunBtn">${ico('play', 'sm')}Send Test</button>
          </form>
          <pre class="probe-out hidden" id="arTestOut" style="margin-top:12px;max-height:220px;white-space:pre-wrap"></pre>
        </div>

        <div class="card mt">
          <div class="card-h">
            <span class="card-t">${ico('log', 'sm')} Recent Routed Requests</span>
            <span class="card-sub" id="arLogSub">—</span>
            <span class="sp"></span>
            <button class="btn sm danger" id="arClearLogsBtn">${ico('trash', 'sm')}Clear Logs</button>
          </div>
          <div class="tbl-wrap" style="max-height:420px">
            <table class="tbl">
              <thead>
                <tr>
                  <th>Time</th>
                  <th>Protocol / Key</th>
                  <th>Requested → Resolved</th>
                  <th>Account</th>
                  <th>Status</th>
                  <th class="num">Latency</th>
                  <th class="num">Tokens / Cost</th>
                </tr>
              </thead>
              <tbody id="arLogBody"><tr><td colspan="7" class="empty">No routed requests yet.</td></tr></tbody>
            </table>
          </div>
        </div>
      </div>`;

    let st = null;
    let activeTab = 'accounts';
    let provFilter = 'all';
    const revealedKeys = new Set();

    const provMeta = {
      claude: { name: 'Claude', cls: 'acc', color: '#d97757' },
      google: { name: 'Google', cls: 'ok', color: '#4285f4' },
      codex: { name: 'Codex', cls: '', color: '#10a37f' },
      openai: { name: 'OpenAI', cls: '', color: '#10a37f' },
      custom: { name: 'Custom', cls: 'warn', color: '#8764b8' },
    };

    const fmtTok = n => {
      n = Number(n || 0);
      if (n >= 1e9) return (n / 1e9).toFixed(2) + 'B';
      if (n >= 1e6) return (n / 1e6).toFixed(2) + 'M';
      if (n >= 1e3) return (n / 1e3).toFixed(1) + 'K';
      return String(Math.round(n));
    };
    const fmtUSD = v => {
      v = Number(v || 0);
      const d = v > 0 && v < 0.05 ? 4 : 2;
      return '$' + v.toFixed(d);
    };
    const copyText = async (txt, msg = 'Copied to clipboard') => {
      try {
        await navigator.clipboard.writeText(txt);
        toast(msg);
      } catch (e) {
        const ta = document.createElement('textarea');
        ta.value = txt;
        document.body.appendChild(ta);
        ta.select();
        document.execCommand('copy');
        ta.remove();
        toast(msg);
      }
    };

    const provBadge = p => {
      const m = provMeta[p] || { name: p, color: '#5e6b7c' };
      return `<span class="badge" style="background:${m.color};color:#fff">${esc(m.name)}</span>`;
    };
    const tierBadge = t => {
      const labels = { 1: 'Tier 1 · Primary', 2: 'Tier 2 · Paid API', 3: 'Tier 3 · Fallback' };
      const cls = t === 1 ? 'ok' : t === 2 ? 'acc' : '';
      return `<span class="badge ${cls}">${esc(labels[t] || ('Tier ' + t))}</span>`;
    };

    const switchTab = tab => {
      activeTab = tab;
      $$('#arTabs button').forEach(b => b.classList.toggle('on', b.dataset.tab === tab));
      $('#arPaneAccounts').classList.toggle('hidden', tab !== 'accounts');
      $('#arPaneKeys').classList.toggle('hidden', tab !== 'keys');
      $('#arPaneCombos').classList.toggle('hidden', tab !== 'combos');
      $('#arPaneLogs').classList.toggle('hidden', tab !== 'logs');
    };

    const saveSettings = async patch => {
      if (!st) return;
      const next = Object.assign({}, st.settings, patch);
      try {
        const r = await api('/api/ai-router/settings', { body: next });
        st.settings = r.settings;
        renderHeader();
        toast('Updated AI Router settings');
      } catch (e) {
        toastErr(e);
        load();
      }
    };

    const renderHeader = () => {
      if (!st) return;
      const cfg = st.settings || {};
      $('#arEnabled').checked = !!cfg.enabled;
      $('#arStatusLbl').textContent = cfg.enabled ? 'Router Active' : 'Router Disabled';
      $('#arStatusLbl').style.color = cfg.enabled ? 'var(--ok)' : 'var(--bad)';
      $('#arStrategy').value = cfg.strategy || 'priority-rr';
      $('#arRequireKey').checked = !!cfg.requireKey;

      const eps = st.endpoints || {};
      $('#arEpOpenAI').textContent = eps.baseUrl || (location.origin + '/v1');
      $('#arEpAnt').textContent = eps.anthropicEnv || location.origin;

      const s = st.stats || {};
      const pc = s.providerCounts || {};
      const provBits = ['claude', 'google', 'codex', 'openai', 'custom']
        .filter(p => pc[p] > 0)
        .map(p => `${provMeta[p].name}: ${pc[p]}`);
      $('#arKpiAcc').textContent = `${s.healthyAccounts || 0} / ${s.totalAccounts || 0}`;
      $('#arKpiAcc').className = 'v ' + ((s.healthyAccounts || 0) > 0 ? 'ok' : 'warn');
      $('#arKpiAccSub').textContent = provBits.length ? provBits.join(' · ') : 'Add Claude, Google or Codex accounts';

      $('#arKpiKey').textContent = `${s.activeKeys || 0} / ${s.totalKeys || 0}`;
      $('#arKpiKeySub').textContent = cfg.requireKey ? 'API Key auth enforced' : 'Open access (Require Key OFF)';

      const totReq = s.totalRequests || 0;
      const okReq = s.successRequests || 0;
      const rate = totReq > 0 ? ((okReq / totReq) * 100).toFixed(1) + '% success' : 'No requests yet';
      $('#arKpiReq').textContent = totReq.toLocaleString('en-US');
      $('#arKpiReqSub').textContent = rate;

      const totTok = (s.inputTokens || 0) + (s.outputTokens || 0);
      $('#arKpiCost').textContent = fmtUSD(s.costUsd || 0);
      $('#arKpiCostSub').textContent = `${fmtTok(totTok)} tokens (${fmtTok(s.inputTokens)} in / ${fmtTok(s.outputTokens)} out)`;

      $('#arTabAccCnt').textContent = `(${(st.accounts || []).length})`;
      $('#arTabKeyCnt').textContent = `(${(st.apiKeys || []).length})`;
      $('#arTabComboCnt').textContent = `(${(st.combos || []).length})`;
      $('#arTabLogCnt').textContent = `(${(st.logs || []).length})`;

      const dl = $('#arModelList');
      if (dl) {
        dl.innerHTML = (st.availableModels || []).map(m => `<option value="${esc(m)}">`).join('');
      }
    };

    const renderAccounts = () => {
      const list = (st.accounts || []).filter(a => provFilter === 'all' || a.provider === provFilter);
      if (!list.length) {
        $('#arAccBody').innerHTML = `<tr><td colspan="7" class="empty">
          No accounts configured yet. Click <b>Add Account</b>, <b>Bulk / JSON Import</b>, or <b>Import Local CLIs</b> to pool your Claude, Google &amp; Codex accounts.
        </td></tr>`;
        return;
      }
      $('#arAccBody').innerHTML = list.map(a => {
        let healthHtml = '';
        if (!a.enabled) {
          healthHtml = `<span class="badge">Disabled</span>`;
        } else if (a.cooldownSec > 0) {
          healthHtml = `<span class="badge warn" title="${esc(a.lastError || '')}">Cooldown ${a.cooldownSec}s</span>`;
        } else if (!a.hasSecret) {
          healthHtml = `<span class="badge bad">No Secret</span>`;
        } else if (a.lastError) {
          healthHtml = `<span class="badge warn" title="${esc(a.lastError)}">Warn</span>`;
        } else {
          healthHtml = `<span class="badge ok">Healthy</span>`;
        }
        const errLine = a.lastError ? `<div class="dim trunc" style="font-size:11px;max-width:210px;color:var(--bad)" title="${esc(a.lastError)}">${esc(a.lastError)}</div>` : '';
        const authBadge = a.authMode === 'oauth'
          ? `<span class="badge" style="font-size:10.5px;background:var(--accent-soft);color:var(--accent)">OAuth${a.hasRefreshToken ? ' + Refresh' : ''}</span>`
          : `<span class="badge" style="font-size:10.5px;background:var(--panel-2);color:var(--text-2);border:1px solid var(--line-2)">API Key</span>`;
        const totTok = (a.inputTokens || 0) + (a.outputTokens || 0);
        return `<tr>
          <td><label class="switch"><input type="checkbox" data-acc-toggle="${esc(a.id)}" ${a.enabled ? 'checked' : ''}><i></i></label></td>
          <td>
            <div class="row" style="gap:6px">${provBadge(a.provider)} <b>${esc(a.label)}</b> ${authBadge}</div>
            <div class="dim mono" style="font-size:11.5px;margin-top:2px">
              ${a.email ? esc(a.email) + ' · ' : ''}${a.defaultModel ? 'default: ' + esc(a.defaultModel) : ''}${a.note ? ' · ' + esc(a.note) : ''}
            </div>
          </td>
          <td>
            ${tierBadge(a.tier)}
            <div class="dim mono" style="font-size:11px;margin-top:2px">weight ${a.weight || 1}${a.source === 'local-cli' ? ' · local CLI' : ''}</div>
          </td>
          <td>
            <div class="mono" style="font-size:12px">${esc(a.secretPreview || '—')}</div>
            <div class="dim mono trunc" style="font-size:11px;max-width:240px" title="${esc(a.effectiveUrl)}">${esc(a.effectiveUrl)}</div>
          </td>
          <td>${healthHtml}${errLine}</td>
          <td class="num mono">
            <div><b>${a.totalRequests || 0}</b> <span class="dim">(${a.successRequests || 0} ok / ${a.errorRequests || 0} err)</span></div>
            <div class="dim" style="font-size:11.5px">${fmtTok(totTok)} tok · ${fmtUSD(a.costUsd || 0)}${a.lastUsedAt ? ' · ' + fmtAgo(a.lastUsedAt) : ''}</div>
          </td>
          <td class="num" style="white-space:nowrap">
            <button class="btn sm" data-acc-test="${esc(a.id)}" title="Send a live ping test to this account">${ico('plug', 'sm')}Test</button>
            ${a.cooldownSec > 0 ? `<button class="btn sm" data-acc-cd="${esc(a.id)}" title="Clear cooldown">Reset</button>` : ''}
            <button class="btn sm ghost icon" data-acc-edit="${esc(a.id)}" title="Edit account">${ico('edit', 'sm')}</button>
            <button class="btn sm ghost icon" data-acc-del="${esc(a.id)}" title="Delete account" style="color:var(--bad)">${ico('trash', 'sm')}</button>
          </td>
        </tr>`;
      }).join('');
    };

    const renderKeys = () => {
      const list = st.apiKeys || [];
      if (!list.length) {
        $('#arKeyBody').innerHTML = `<tr><td colspan="6" class="empty">
          No API keys created yet. Click <b>Create / Set API Key</b> to generate or set a custom API key so clients (Claude Code, Codex, Cursor, etc.) can connect to this server.
        </td></tr>`;
        return;
      }
      $('#arKeyBody').innerHTML = list.map(k => {
        const shown = revealedKeys.has(k.id);
        const scopeBits = [];
        if (k.allowedProviders && k.allowedProviders.length) scopeBits.push('providers: ' + k.allowedProviders.join(', '));
        else scopeBits.push('all providers');
        if (k.allowedModels && k.allowedModels.length) scopeBits.push('models: ' + k.allowedModels.join(', '));
        if (k.defaultCombo) scopeBits.push('default: ' + k.defaultCombo);
        if (k.rateLimitRpm > 0) scopeBits.push(k.rateLimitRpm + ' RPM');
        if (k.monthlyBudgetUsd > 0) scopeBits.push('cap $' + k.monthlyBudgetUsd);
        const totTok = (k.inputTokens || 0) + (k.outputTokens || 0);
        return `<tr>
          <td><label class="switch"><input type="checkbox" data-key-toggle="${esc(k.id)}" ${k.enabled ? 'checked' : ''}><i></i></label></td>
          <td>
            <div><b>${esc(k.name)}</b></div>
            ${k.note ? `<div class="dim" style="font-size:11.5px">${esc(k.note)}</div>` : ''}
          </td>
          <td>
            <div class="row" style="gap:6px">
              <code class="mono" style="font-size:12px">${esc(shown ? k.key : (k.keyPreview || k.key))}</code>
              <button class="btn sm ghost" data-key-reveal="${esc(k.id)}">${shown ? 'Hide' : 'Show'}</button>
              <button class="btn sm" data-key-copy="${esc(k.id)}">Copy</button>
            </div>
          </td>
          <td class="dim" style="font-size:12px">${esc(scopeBits.join(' · '))}</td>
          <td class="num mono">
            <div><b>${k.totalRequests || 0}</b> reqs · ${fmtUSD(k.costUsd || 0)}</div>
            <div class="dim" style="font-size:11.5px">${fmtTok(totTok)} tok${k.lastUsedAt ? ' · ' + fmtAgo(k.lastUsedAt) : ''}</div>
          </td>
          <td class="num" style="white-space:nowrap">
            <button class="btn sm ghost icon" data-key-edit="${esc(k.id)}" title="Edit key">${ico('edit', 'sm')}</button>
            <button class="btn sm ghost icon" data-key-del="${esc(k.id)}" title="Delete key" style="color:var(--bad)">${ico('trash', 'sm')}</button>
          </td>
        </tr>`;
      }).join('');
    };

    const renderCombos = () => {
      const list = st.combos || [];
      if (!list.length) {
        $('#arComboBody').innerHTML = `<tr><td colspan="4" class="empty">No combos configured. Click <b>New Combo</b> to define a fallback model chain.</td></tr>`;
        return;
      }
      $('#arComboBody').innerHTML = list.map(c => `<tr>
        <td>
          <div class="row" style="gap:6px">
            <code class="mono" style="font-weight:700;font-size:13px">${esc(c.name)}</code>
            ${c.enabled ? '<span class="badge ok">Active</span>' : '<span class="badge">Disabled</span>'}
          </div>
        </td>
        <td>
          <div class="row" style="gap:6px;flex-wrap:wrap">
            ${(c.targets || []).map((t, i) => `${i > 0 ? '<span class="dim">→</span>' : ''}<span class="badge" style="background:var(--panel-2);color:var(--text);border:1px solid var(--line-2);font-family:var(--mono)">${esc(t)}</span>`).join('')}
          </div>
        </td>
        <td class="dim">${esc(c.description || '—')}</td>
        <td class="num" style="white-space:nowrap">
          <button class="btn sm ghost icon" data-combo-edit="${esc(c.id)}" title="Edit combo">${ico('edit', 'sm')}</button>
          <button class="btn sm ghost icon" data-combo-del="${esc(c.id)}" title="Delete combo" style="color:var(--bad)">${ico('trash', 'sm')}</button>
        </td>
      </tr>`).join('');
    };

    const renderLogs = () => {
      const logs = st.logs || [];
      $('#arLogSub').textContent = `${logs.length} recent request(s)`;
      if (!logs.length) {
        $('#arLogBody').innerHTML = `<tr><td colspan="7" class="empty">No routed requests yet. Send a test request above or point Claude Code / Codex / Cursor at the endpoint.</td></tr>`;
        return;
      }
      $('#arLogBody').innerHTML = logs.map(l => {
        const ok = l.status >= 200 && l.status < 300 && !l.error;
        const stBadge = ok ? `<span class="badge ok">${l.status}</span>` : `<span class="badge bad">${l.status || 'ERR'}</span>`;
        const protoLbl = l.protocol === 'anthropic-messages' ? 'Anthropic' : l.protocol === 'openai-responses' ? 'Responses' : 'OpenAI';
        const tok = (l.inputTokens || 0) + (l.outputTokens || 0);
        return `<tr>
          <td class="dim mono" style="white-space:nowrap">${l.time ? fmtAgo(l.time) : '—'}</td>
          <td>
            <span class="badge" style="font-size:10.5px">${protoLbl}${l.stream ? ' SSE' : ''}</span>
            <div class="dim" style="font-size:11px;margin-top:2px">${esc(l.keyName || 'no-key')}</div>
          </td>
          <td class="mono" style="font-size:12px">
            <div>${esc(l.requestedModel || 'auto')}</div>
            ${l.resolvedModel && l.resolvedModel !== l.requestedModel ? `<div class="dim">→ ${esc(l.resolvedModel)}</div>` : ''}
          </td>
          <td>
            ${l.provider ? provBadge(l.provider) : ''} <span style="font-size:12.5px">${esc(l.accountLabel || '—')}</span>
            ${l.attempts > 1 ? `<span class="badge warn" style="font-size:10px;margin-left:4px">${l.attempts} tries</span>` : ''}
            ${l.error ? `<div class="dim trunc" style="font-size:11px;max-width:240px;color:var(--bad)" title="${esc(l.error)}">${esc(l.error)}</div>` : ''}
          </td>
          <td>${stBadge}</td>
          <td class="num mono dim">${l.latencyMs || 0}ms</td>
          <td class="num mono">
            <div>${fmtTok(tok)}</div>
            <div class="dim" style="font-size:11px">${fmtUSD(l.costUsd || 0)}</div>
          </td>
        </tr>`;
      }).join('');
    };

    const renderAll = () => {
      if (!st) return;
      renderHeader();
      renderAccounts();
      renderKeys();
      renderCombos();
      renderLogs();
    };

    const load = async () => {
      try {
        st = await api('/api/ai-router/state');
        renderAll();
      } catch (e) {
        toastErr(e);
      }
    };

    // ---------- Modals ----------

    const openAccountModal = (existing = null) => {
      const provs = (st && st.providers) || [];
      const curProv = existing ? existing.provider : 'claude';
      const curAuth = existing ? existing.authMode : 'api_key';
      let curFlow = null;
      let oauthPollTimer = null;
      const stopOAuthPoll = () => {
        if (oauthPollTimer) { clearInterval(oauthPollTimer); oauthPollTimer = null; }
      };
      const m = openModal({
        title: existing ? `Edit Account · ${esc(existing.label)}` : 'Add AI Provider Account',
        onClose: stopOAuthPoll,
        body: `<form class="form" id="arAccForm">
          <div class="grid g2" style="gap:10px">
            <label class="field"><span>Provider</span>
              <select name="provider">
                <option value="claude" ${curProv === 'claude' ? 'selected' : ''}>Claude (Anthropic)</option>
                <option value="google" ${curProv === 'google' ? 'selected' : ''}>Google Gemini</option>
                <option value="codex" ${curProv === 'codex' ? 'selected' : ''}>Codex (ChatGPT / OpenAI)</option>
                <option value="openai" ${curProv === 'openai' ? 'selected' : ''}>OpenAI API</option>
                <option value="custom" ${curProv === 'custom' ? 'selected' : ''}>OpenAI-Compatible (Custom)</option>
              </select>
            </label>
            <label class="field"><span>Auth Mode</span>
              <select name="authMode">
                <option value="api_key" ${curAuth === 'api_key' ? 'selected' : ''}>API Key</option>
                <option value="oauth" ${curAuth === 'oauth' ? 'selected' : ''}>OAuth Token (CLI / Subscription)</option>
              </select>
            </label>
            <label class="field"><span>Account Label *</span>
              <input name="label" required value="${esc(existing ? existing.label : '')}" placeholder="e.g. Claude Max #1 or Google Pro #2">
            </label>
            <label class="field"><span>Email (optional)</span>
              <input name="email" value="${esc(existing ? existing.email : '')}" placeholder="user@example.com">
            </label>
          </div>

          <div id="arApiKeyWrap">
            <label class="field"><span>API Key ${existing ? '(leave blank to keep existing)' : '*'}</span>
              <input name="apiKey" type="password" class="mono" autocomplete="off" placeholder="sk-ant-... / AIza... / sk-...">
            </label>
          </div>

          <div id="arOAuthWrap" class="hidden">
            <div id="arOAuthLinkCard" style="padding:12px;border-radius:10px;background:var(--panel-2);border:1px solid var(--line);margin-bottom:12px">
              <div class="row" style="justify-content:space-between;gap:8px;margin-bottom:6px">
                <b style="font-size:13px">${ico('link', 'sm')} Quick OAuth Login Link</b>
                <button type="button" class="btn sm primary" id="arOAuthGenBtn">${ico('route', 'sm')}Generate Login Link</button>
              </div>
              <div class="dim" id="arOAuthHelp" style="font-size:12px;line-height:1.45"></div>
              <div id="arOAuthStepBox" class="hidden" style="margin-top:10px;padding-top:10px;border-top:1px solid var(--line)">
                <div class="dim" id="arOAuthInstr" style="font-size:12px;margin-bottom:8px;color:var(--txt)"></div>
                <div class="row" style="gap:6px;margin-bottom:8px">
                  <input type="text" readonly class="mono" id="arOAuthUrlOut" style="flex:1;min-width:160px;font-size:11.5px">
                  <button type="button" class="btn sm" id="arOAuthCopyBtn">Copy Link</button>
                  <a class="btn sm primary" id="arOAuthOpenBtn" href="#" target="_blank" rel="noopener noreferrer">Open Login ↗</a>
                </div>
                <div class="row" style="gap:6px">
                  <input type="text" class="mono" id="arOAuthCodeIn" style="flex:1;min-width:180px;font-size:12px" autocomplete="off" spellcheck="false" placeholder="Paste code#state or redirected callback URL…">
                  <button type="button" class="btn sm ok" id="arOAuthExchBtn">${ico('check', 'sm')}Exchange &amp; Save</button>
                </div>
              </div>
            </div>
            <label class="field"><span>OAuth Access Token ${existing ? '(leave blank to keep existing)' : '(or auto-filled via Login Link above)'}</span>
              <input name="accessToken" type="password" class="mono" autocomplete="off" placeholder="sk-ant-oat01-... / eyJ... / ya29...">
            </label>
            <div class="grid g2" style="gap:10px;margin-top:8px">
              <label class="field"><span>OAuth Refresh Token (optional, for auto-refresh)</span>
                <input name="refreshToken" type="password" class="mono" autocomplete="off" placeholder="sk-ant-ort01-... / refresh_token">
              </label>
              <label class="field"><span id="arAccIdLbl">Account ID / Project ID (optional)</span>
                <input name="accountId" class="mono" value="${esc(existing ? existing.accountId : '')}" placeholder="chatgpt-account-id or GCP project">
              </label>
              <label class="field"><span>OAuth Client ID (optional)</span>
                <input name="clientId" class="mono" value="${esc(existing ? existing.clientId : '')}" placeholder="Default CLI client ID">
              </label>
              <label class="field"><span>OAuth Client Secret (optional, Google)</span>
                <input name="clientSecret" type="password" class="mono" autocomplete="off" placeholder="Leave blank if public PKCE client">
              </label>
            </div>
          </div>

          <div class="grid g3" style="gap:10px">
            <label class="field"><span>Priority Tier</span>
              <select name="tier">
                <option value="1" ${(!existing || existing.tier === 1) ? 'selected' : ''}>Tier 1 · Primary / Sub</option>
                <option value="2" ${(existing && existing.tier === 2) ? 'selected' : ''}>Tier 2 · Paid API</option>
                <option value="3" ${(existing && existing.tier === 3) ? 'selected' : ''}>Tier 3 · Fallback / Free</option>
              </select>
            </label>
            <label class="field"><span>Weight</span>
              <input name="weight" type="number" min="1" max="100" class="mono" value="${existing ? (existing.weight || 1) : 1}">
            </label>
            <label class="field"><span>Default Model (optional)</span>
              <input name="defaultModel" class="mono" value="${esc(existing ? existing.defaultModel : '')}" placeholder="e.g. claude-sonnet-4-6">
            </label>
          </div>

          <div class="grid g2" style="gap:10px">
            <label class="field"><span>Custom Base URL <span class="dim" id="arUrlHint">(optional)</span></span>
              <input name="baseUrl" class="mono" value="${esc(existing ? existing.baseUrl : '')}" placeholder="https://api.anthropic.com">
            </label>
            <label class="field"><span>Allowed Models (comma-separated, blank = all)</span>
              <input name="models" class="mono" value="${esc(existing && existing.models ? existing.models.join(', ') : '')}" placeholder="claude-sonnet-4-6, claude-opus-4-6">
            </label>
          </div>

          <label class="field"><span>Note (optional)</span>
            <input name="note" value="${esc(existing ? existing.note : '')}" placeholder="e.g. Work subscription, $200/mo">
          </label>
          <label class="row" style="cursor:pointer;justify-content:space-between">
            <span><b>Enable Account</b></span>
            <label class="switch"><input type="checkbox" name="enabled" ${(!existing || existing.enabled) ? 'checked' : ''}><i></i></label>
          </label>
        </form>`,
        foot: `<button class="btn" data-close>Cancel</button><button class="btn primary" id="arAccSaveBtn">${ico('save', 'sm')}${existing ? 'Save Changes' : 'Add Account'}</button>`,
      });

      const f = $('#arAccForm', m);
      const resetOAuthUI = () => {
        stopOAuthPoll();
        curFlow = null;
        $('#arOAuthStepBox', m).classList.add('hidden');
        $('#arOAuthCodeIn', m).value = '';
        $('#arOAuthUrlOut', m).value = '';
      };
      const syncFields = () => {
        const p = f.provider.value;
        const am = f.authMode.value;
        const sp = provs.find(x => x.id === p);
        $('#arApiKeyWrap', m).classList.toggle('hidden', am === 'oauth');
        $('#arOAuthWrap', m).classList.toggle('hidden', am !== 'oauth');
        const supportsOAuthLink = (p === 'claude' || p === 'codex' || p === 'google');
        $('#arOAuthLinkCard', m).classList.toggle('hidden', !supportsOAuthLink);
        if (p === 'claude') {
          $('#arOAuthHelp', m).innerHTML = 'Sign in directly with your <b>Claude Pro / Max</b> subscription via Claude PKCE (no Client ID required).';
        } else if (p === 'codex') {
          $('#arOAuthHelp', m).innerHTML = 'Sign in directly with <b>ChatGPT Plus / Pro</b> via OpenAI Codex PKCE (no Client ID required).';
        } else if (p === 'google') {
          const cbUrl = location.origin + '/api/ai-router/oauth/callback';
          $('#arOAuthHelp', m).innerHTML = `Add Authorized Redirect URI <code class="mono" style="user-select:all">${esc(cbUrl)}</code> in Google Cloud Console &amp; fill Client ID (+ Secret if Web app) below, then generate link — or switch Auth Mode to <b>API Key</b> (<code class="mono">AIza...</code>).`;
        }
        if (sp) {
          f.baseUrl.placeholder = am === 'oauth' && sp.oauthUrl ? sp.oauthUrl : sp.defaultUrl;
          f.defaultModel.placeholder = sp.defaultModel || '';
        }
        $('#arUrlHint', m).textContent = p === 'custom' ? '(required)' : '(optional override)';
        if (!existing && am === 'oauth' && f.tier.value === '2') f.tier.value = '1';
      };
      f.provider.onchange = () => { resetOAuthUI(); syncFields(); };
      f.authMode.onchange = () => { resetOAuthUI(); syncFields(); };
      syncFields();

      $('#arOAuthGenBtn', m).onclick = async () => {
        const btn = $('#arOAuthGenBtn', m);
        btn.disabled = true;
        try {
          resetOAuthUI();
          const models = f.models.value.split(',').map(s => s.trim()).filter(Boolean);
          const r = await api('/api/ai-router/oauth/start', {
            body: {
              id: existing ? existing.id : '',
              provider: f.provider.value,
              label: f.label.value.trim(),
              email: f.email.value.trim(),
              clientId: f.clientId.value.trim(),
              clientSecret: f.clientSecret.value.trim(),
              accountId: f.accountId.value.trim(),
              baseUrl: f.baseUrl.value.trim(),
              defaultModel: f.defaultModel.value.trim(),
              models,
              tier: parseInt(f.tier.value, 10) || 1,
              weight: parseInt(f.weight.value, 10) || 1,
              note: f.note.value.trim(),
            },
          });
          curFlow = r;
          $('#arOAuthStepBox', m).classList.remove('hidden');
          $('#arOAuthInstr', m).textContent = r.instructions || '';
          $('#arOAuthUrlOut', m).value = r.authUrl || '';
          $('#arOAuthOpenBtn', m).href = r.authUrl || '#';
          $('#arOAuthCodeIn', m).placeholder = r.flowType === 'paste_code'
            ? 'Paste Authentication Code (code#state)…'
            : 'Paste full redirected callback URL (or ?code=...)…';

          if (r.flowType === 'web_callback' || r.flowType === 'paste_callback') {
            oauthPollTimer = setInterval(async () => {
              if (!curFlow || curFlow.flowId !== r.flowId) return;
              try {
                const stRes = await api('/api/ai-router/oauth/status?flowId=' + encodeURIComponent(r.flowId));
                if (stRes.done) {
                  stopOAuthPoll();
                  if (stRes.error) {
                    toastErr(stRes.error);
                  } else if (stRes.account) {
                    toast(`Connected ${stRes.account.label} via OAuth`);
                    m.close();
                    load();
                  }
                }
              } catch (_) {}
            }, 1500);
          }
          toast('OAuth login link ready');
        } catch (e) { toastErr(e); }
        btn.disabled = false;
      };

      $('#arOAuthCopyBtn', m).onclick = () => {
        const u = $('#arOAuthUrlOut', m).value;
        if (u) copyText(u, 'OAuth login link copied');
      };

      $('#arOAuthExchBtn', m).onclick = async () => {
        if (!curFlow || !curFlow.flowId) {
          toastErr('Generate a login link first');
          return;
        }
        const code = $('#arOAuthCodeIn', m).value.trim();
        if (!code) {
          toastErr('Paste the Authentication Code or callback URL first');
          return;
        }
        const btn = $('#arOAuthExchBtn', m);
        btn.disabled = true;
        try {
          const models = f.models.value.split(',').map(s => s.trim()).filter(Boolean);
          const res = await api('/api/ai-router/oauth/exchange', {
            body: {
              flowId: curFlow.flowId,
              code,
              label: f.label.value.trim(),
              email: f.email.value.trim(),
              accountId: f.accountId.value.trim(),
              baseUrl: f.baseUrl.value.trim(),
              defaultModel: f.defaultModel.value.trim(),
              models,
              tier: parseInt(f.tier.value, 10) || 1,
              weight: parseInt(f.weight.value, 10) || 1,
              note: f.note.value.trim(),
            },
          });
          toast(`Connected ${res.account ? res.account.label : 'OAuth account'}`);
          m.close();
          load();
        } catch (e) { toastErr(e); }
        btn.disabled = false;
      };

      $('#arAccSaveBtn', m).onclick = async () => {
        const models = f.models.value.split(',').map(s => s.trim()).filter(Boolean);
        const body = {
          id: existing ? existing.id : '',
          label: f.label.value.trim(),
          provider: f.provider.value,
          authMode: f.authMode.value,
          email: f.email.value.trim(),
          note: f.note.value.trim(),
          apiKey: f.apiKey.value.trim(),
          accessToken: f.accessToken.value.trim(),
          refreshToken: f.refreshToken.value.trim(),
          accountId: f.accountId.value.trim(),
          clientId: f.clientId.value.trim(),
          clientSecret: f.clientSecret.value.trim(),
          baseUrl: f.baseUrl.value.trim(),
          defaultModel: f.defaultModel.value.trim(),
          models,
          tier: parseInt(f.tier.value, 10) || 1,
          weight: parseInt(f.weight.value, 10) || 1,
          enabled: f.enabled.checked,
        };
        try {
          await api('/api/ai-router/accounts', { body });
          toast(existing ? 'Updated account' : 'Added account to pool');
          m.close();
          load();
        } catch (e) { toastErr(e); }
      };
    };

    const openBulkImportModal = () => {
      const m = openModal({
        title: 'Bulk / JSON Credential Import',
        body: `<form class="form" id="arBulkForm">
          <div class="note info" style="margin:0">
            Paste one credential per line (<code class="mono">sk-ant-...</code>, <code class="mono">AIza...</code>, or <code class="mono">Account Name|key</code>)
            <b>OR</b> paste raw JSON from Claude <code class="mono">.credentials.json</code>, Codex <code class="mono">auth.json</code>, or Gemini <code class="mono">oauth_creds.json</code>.
          </div>
          <div class="grid g3" style="gap:10px">
            <label class="field"><span>Provider (auto-detect if blank)</span>
              <select name="provider">
                <option value="">Auto-detect</option>
                <option value="claude">Claude (Anthropic)</option>
                <option value="google">Google Gemini</option>
                <option value="codex">Codex (ChatGPT / OpenAI)</option>
                <option value="openai">OpenAI API</option>
                <option value="custom">Custom OpenAI-Compatible</option>
              </select>
            </label>
            <label class="field"><span>Auth Mode</span>
              <select name="authMode">
                <option value="">Auto-detect</option>
                <option value="api_key">API Key</option>
                <option value="oauth">OAuth Token</option>
              </select>
            </label>
            <label class="field"><span>Priority Tier</span>
              <select name="tier">
                <option value="1">Tier 1 · Primary</option>
                <option value="2" selected>Tier 2 · Paid API</option>
                <option value="3">Tier 3 · Fallback</option>
              </select>
            </label>
          </div>
          <label class="field"><span>Custom Base URL (only for Custom provider)</span>
            <input name="baseUrl" class="mono" placeholder="https://openrouter.ai/api/v1">
          </label>
          <label class="field"><span>Credentials Payload</span>
            <textarea name="payload" rows="7" placeholder="Claude Work|sk-ant-api03-...&#10;Gemini #1|AIzaSy...&#10;Gemini #2|AIzaSy..."></textarea>
          </label>
        </form>`,
        foot: `<button class="btn" data-close>Cancel</button><button class="btn primary" id="arBulkGoBtn">${ico('up', 'sm')}Import Accounts</button>`,
      });
      $('#arBulkGoBtn', m).onclick = async () => {
        const f = $('#arBulkForm', m);
        try {
          const r = await api('/api/ai-router/accounts/import-bulk', {
            body: {
              provider: f.provider.value,
              authMode: f.authMode.value,
              tier: parseInt(f.tier.value, 10) || 2,
              baseUrl: f.baseUrl.value.trim(),
              payload: f.payload.value,
            },
          });
          toast(`Imported ${r.imported} account(s)`);
          m.close();
          load();
        } catch (e) { toastErr(e); }
      };
    };

    const openKeyModal = (existing = null) => {
      const combos = (st && st.combos) || [];
      const allowedSet = new Set((existing && existing.allowedProviders) || []);
      const m = openModal({
        title: existing ? `Edit API Key · ${esc(existing.name)}` : 'Create / Set Router API Key',
        body: `<form class="form" id="arKeyForm">
          <label class="field"><span>Key Name *</span>
            <input name="name" required value="${esc(existing ? existing.name : '')}" placeholder="e.g. Claude Code Mac, Cursor, Codex CLI">
          </label>
          <label class="field"><span>API Key Value (leave blank to auto-generate, or enter your own custom key)</span>
            <div class="row" style="gap:6px">
              <input name="key" class="mono" style="flex:1" value="${esc(existing ? existing.key : '')}" placeholder="sk-tns-... (auto-generated if blank)">
              <button class="btn sm" type="button" id="arGenKeyBtn">Generate</button>
            </div>
          </label>
          <div class="field">
            <span>Allowed Providers (leave all unchecked to allow every provider)</span>
            <div class="row" style="gap:14px;padding:4px 0">
              ${['claude', 'google', 'codex', 'openai', 'custom'].map(p => `
                <label class="row" style="gap:5px;cursor:pointer;font-weight:400">
                  <input type="checkbox" name="ap_${p}" ${allowedSet.has(p) ? 'checked' : ''}> ${provMeta[p].name}
                </label>`).join('')}
            </div>
          </div>
          <div class="grid g2" style="gap:10px">
            <label class="field"><span>Allowed Models (comma-separated, blank = all)</span>
              <input name="allowedModels" class="mono" value="${esc(existing && existing.allowedModels ? existing.allowedModels.join(', ') : '')}" placeholder="auto, claude-*, gemini-*">
            </label>
            <label class="field"><span>Default Combo (when model = auto)</span>
              <select name="defaultCombo">
                <option value="">Router Default</option>
                ${combos.map(c => `<option value="${esc(c.name)}" ${existing && existing.defaultCombo === c.name ? 'selected' : ''}>${esc(c.name)}</option>`).join('')}
              </select>
            </label>
            <label class="field"><span>Rate Limit (RPM, 0 = unlimited)</span>
              <input name="rateLimitRpm" type="number" min="0" class="mono" value="${existing ? (existing.rateLimitRpm || 0) : 0}">
            </label>
            <label class="field"><span>Budget Cap (USD, 0 = unlimited)</span>
              <input name="monthlyBudgetUsd" type="number" step="any" min="0" class="mono" value="${existing ? (existing.monthlyBudgetUsd || 0) : 0}">
            </label>
          </div>
          <label class="field"><span>Note (optional)</span>
            <input name="note" value="${esc(existing ? existing.note : '')}" placeholder="Optional description">
          </label>
          <label class="row" style="cursor:pointer;justify-content:space-between">
            <span><b>Enable API Key</b></span>
            <label class="switch"><input type="checkbox" name="enabled" ${(!existing || existing.enabled) ? 'checked' : ''}><i></i></label>
          </label>
        </form>`,
        foot: `<button class="btn" data-close>Cancel</button><button class="btn primary" id="arKeySaveBtn">${ico('save', 'sm')}${existing ? 'Save Key' : 'Create API Key'}</button>`,
      });

      const f = $('#arKeyForm', m);
      $('#arGenKeyBtn', m).onclick = () => {
        const arr = new Uint8Array(20);
        crypto.getRandomValues(arr);
        f.key.value = 'sk-tns-' + [...arr].map(b => b.toString(16).padStart(2, '0')).join('');
      };
      $('#arKeySaveBtn', m).onclick = async () => {
        const allowedProviders = ['claude', 'google', 'codex', 'openai', 'custom'].filter(p => f['ap_' + p].checked);
        const allowedModels = f.allowedModels.value.split(',').map(s => s.trim()).filter(Boolean);
        try {
          const r = await api('/api/ai-router/keys', {
            body: {
              id: existing ? existing.id : '',
              name: f.name.value.trim(),
              key: f.key.value.trim(),
              enabled: f.enabled.checked,
              allowedProviders,
              allowedModels,
              defaultCombo: f.defaultCombo.value,
              rateLimitRpm: parseInt(f.rateLimitRpm.value, 10) || 0,
              monthlyBudgetUsd: parseFloat(f.monthlyBudgetUsd.value) || 0,
              note: f.note.value.trim(),
            },
          });
          if (!existing && r.apiKey && r.apiKey.key) {
            revealedKeys.add(r.apiKey.id);
            copyText(r.apiKey.key, 'API key created & copied to clipboard');
          } else {
            toast('Saved API key');
          }
          m.close();
          load();
        } catch (e) { toastErr(e); }
      };
    };

    const openComboModal = (existing = null) => {
      const quickModels = [
        'claude/claude-sonnet-4-6',
        'claude/claude-opus-4-6',
        'codex/gpt-5.3-codex',
        'google/gemini-2.5-pro',
        'google/gemini-2.5-flash',
        'openai/gpt-4o',
      ];
      const m = openModal({
        title: existing ? `Edit Combo · ${esc(existing.name)}` : 'New Model Combo (Fallback Chain)',
        body: `<form class="form" id="arComboForm">
          <div class="grid g2" style="gap:10px">
            <label class="field"><span>Virtual Model Name *</span>
              <input name="name" class="mono" required value="${esc(existing ? existing.name : '')}" placeholder="e.g. coding, smart, cheap">
            </label>
            <label class="field"><span>Description</span>
              <input name="description" value="${esc(existing ? existing.description : '')}" placeholder="e.g. Claude primary -> Codex -> Gemini">
            </label>
          </div>
          <label class="field"><span>Ordered Fallback Targets (one per line, format: provider/model)</span>
            <textarea name="targets" rows="5" placeholder="claude/claude-sonnet-4-6&#10;codex/gpt-5.3-codex&#10;google/gemini-2.5-pro">${esc(existing && existing.targets ? existing.targets.join('\n') : '')}</textarea>
          </label>
          <div class="row" style="gap:6px;flex-wrap:wrap">
            <span class="dim" style="font-size:12px">Quick add:</span>
            ${quickModels.map(qm => `<button type="button" class="btn sm" data-add-t="${esc(qm)}">+ ${esc(qm)}</button>`).join('')}
          </div>
          <label class="row" style="cursor:pointer;justify-content:space-between">
            <span><b>Enable Combo</b></span>
            <label class="switch"><input type="checkbox" name="enabled" ${(!existing || existing.enabled) ? 'checked' : ''}><i></i></label>
          </label>
        </form>`,
        foot: `<button class="btn" data-close>Cancel</button><button class="btn primary" id="arComboSaveBtn">${ico('save', 'sm')}Save Combo</button>`,
      });
      const f = $('#arComboForm', m);
      m.onclick = e => {
        const b = e.target.closest('[data-add-t]');
        if (!b) return;
        const cur = f.targets.value.trim();
        f.targets.value = (cur ? cur + '\n' : '') + b.dataset.addT;
      };
      $('#arComboSaveBtn', m).onclick = async () => {
        const targets = f.targets.value.split('\n').map(s => s.trim()).filter(Boolean);
        try {
          await api('/api/ai-router/combos', {
            body: {
              id: existing ? existing.id : '',
              name: f.name.value.trim(),
              description: f.description.value.trim(),
              enabled: f.enabled.checked,
              targets,
            },
          });
          toast('Saved combo');
          m.close();
          load();
        } catch (e) { toastErr(e); }
      };
    };

    const openGuideModal = () => {
      const keys = (st && st.apiKeys) || [];
      const eps = (st && st.endpoints) || {};
      const baseV1 = eps.baseUrl || (location.origin + '/v1');
      const antBase = eps.anthropicEnv || location.origin;
      const defaultKey = keys.length ? keys[0].key : 'YOUR_API_KEY';

      const buildSnippets = key => ({
        claude: `export ANTHROPIC_BASE_URL="${antBase}"\nexport ANTHROPIC_AUTH_TOKEN="${key}"\nexport ANTHROPIC_API_KEY="${key}"\nclaude`,
        codex: `export OPENAI_BASE_URL="${baseV1}"\nexport OPENAI_API_KEY="${key}"\ncodex`,
        cursor: `Base URL : ${baseV1}\nAPI Key  : ${key}\nModels   : auto, fast, claude/claude-sonnet-4-6, codex/gpt-5.3-codex, google/gemini-2.5-pro`,
        curl: `curl ${baseV1}/chat/completions \\\n  -H "Authorization: Bearer ${key}" \\\n  -H "Content-Type: application/json" \\\n  -d '{"model":"auto","messages":[{"role":"user","content":"Hello from 9Router!"}]}'`,
      });

      const m = openModal({
        title: 'Connect AI Tools to Server Router (9Router Setup)',
        size: 'lg',
        body: `<div class="form">
          ${keys.length ? `<label class="field"><span>Select Router API Key for Snippets</span>
            <select id="arGuideKeySel">${keys.map(k => `<option value="${esc(k.key)}">${esc(k.name)} (${esc(k.keyPreview || k.key)})</option>`).join('')}</select>
          </label>` : `<div class="note warn" style="margin:0">You have not created a Router API key yet. Create one in the <b>API Keys</b> tab first.</div>`}
          <div>
            <div class="row" style="justify-content:space-between;margin-bottom:4px"><b>1. Claude Code CLI (Anthropic /v1/messages)</b><button class="btn sm" data-copy-sn="claude">Copy</button></div>
            <pre class="probe-out" id="arSnClaude" style="margin:0"></pre>
          </div>
          <div>
            <div class="row" style="justify-content:space-between;margin-bottom:4px"><b>2. OpenAI Codex CLI (OpenAI /v1)</b><button class="btn sm" data-copy-sn="codex">Copy</button></div>
            <pre class="probe-out" id="arSnCodex" style="margin:0"></pre>
          </div>
          <div>
            <div class="row" style="justify-content:space-between;margin-bottom:4px"><b>3. Cursor / Cline / Roo Code / OpenWebUI</b><button class="btn sm" data-copy-sn="cursor">Copy</button></div>
            <pre class="probe-out" id="arSnCursor" style="margin:0"></pre>
          </div>
          <div>
            <div class="row" style="justify-content:space-between;margin-bottom:4px"><b>4. Quick curl Test</b><button class="btn sm" data-copy-sn="curl">Copy</button></div>
            <pre class="probe-out" id="arSnCurl" style="margin:0"></pre>
          </div>
        </div>`,
        foot: `<button class="btn primary" data-close>Done</button>`,
      });

      let curSn = buildSnippets(defaultKey);
      const paint = () => {
        $('#arSnClaude', m).textContent = curSn.claude;
        $('#arSnCodex', m).textContent = curSn.codex;
        $('#arSnCursor', m).textContent = curSn.cursor;
        $('#arSnCurl', m).textContent = curSn.curl;
      };
      paint();
      const sel = $('#arGuideKeySel', m);
      if (sel) sel.onchange = () => { curSn = buildSnippets(sel.value); paint(); };
      m.onclick = e => {
        const b = e.target.closest('[data-copy-sn]');
        if (!b) return;
        copyText(curSn[b.dataset.copySn], 'Snippet copied');
      };
    };

    // ---------- Event bindings ----------

    $('#arEnabled').onchange = e => saveSettings({ enabled: e.target.checked });
    $('#arStrategy').onchange = e => saveSettings({ strategy: e.target.value });
    $('#arRequireKey').onchange = e => saveSettings({ requireKey: e.target.checked });
    $('#arRefreshBtn').onclick = () => load();
    $('#arGuideBtn').onclick = () => openGuideModal();
    $('#arCopyOpenAI').onclick = () => copyText($('#arEpOpenAI').textContent, 'Copied OpenAI /v1 URL');
    $('#arCopyAnt').onclick = () => copyText($('#arEpAnt').textContent, 'Copied Anthropic Base URL');

    $('#arTabs').onclick = e => {
      const b = e.target.closest('[data-tab]');
      if (b) switchTab(b.dataset.tab);
    };
    $('#arProvFilter').onclick = e => {
      const b = e.target.closest('[data-pf]');
      if (!b) return;
      provFilter = b.dataset.pf;
      $$('#arProvFilter button').forEach(x => x.classList.toggle('on', x === b));
      renderAccounts();
    };

    const openQuickOAuthModal = async (prov) => {
      const titles = { claude: 'Connect Claude (OAuth)', codex: 'Connect Codex / ChatGPT (OAuth)', google: 'Connect Google Gemini (OAuth)' };
      let poll = null;
      let activeFlow = null;
      const stopPoll = () => { if (poll) { clearInterval(poll); poll = null; } };
      const m = openModal({
        title: titles[prov] || 'Connect OAuth Account',
        onClose: stopPoll,
        body: `<div id="arQBody"><div class="dim" style="padding:14px">Preparing login link…</div></div>`,
        foot: `<button class="btn" data-close>Close</button><span id="arQFootAct"></span>`,
      });

      const startAndShowFlow = async (extraOpts = {}) => {
        stopPoll();
        $('#arQBody', m).innerHTML = `<div class="dim" style="padding:14px">Generating PKCE login link…</div>`;
        $('#arQFootAct', m).innerHTML = '';
        const r = await api('/api/ai-router/oauth/start', Object.assign({ body: Object.assign({ provider: prov, tier: 1 }, extraOpts) }));
        activeFlow = r;
        const canPaste = true;
        const placeholder = r.flowType === 'paste_code'
          ? 'Paste Authentication Code (code#state)…'
          : 'Auto-waiting for callback (or paste redirected URL here)…';
        $('#arQBody', m).innerHTML = `<form class="form" id="arQForm">
          <div class="note info" style="margin:0">${esc(r.instructions || '')}</div>
          <label class="field"><span>OAuth Login URL (open on any browser or copy to another device)</span>
            <div class="row" style="gap:6px">
              <input type="text" readonly class="mono" id="arQUrl" style="flex:1;min-width:180px;font-size:11.5px" value="${esc(r.authUrl || '')}">
              <button type="button" class="btn sm" id="arQCopyBtn">Copy Link</button>
              <a class="btn sm primary" id="arQOpenBtn" href="${esc(r.authUrl || '#')}" target="_blank" rel="noopener noreferrer">Open Login ↗</a>
            </div>
          </label>
          <div class="grid g2" style="gap:10px">
            <label class="field"><span>Account Label (optional)</span>
              <input id="arQLabel" placeholder="Auto-filled from your account email">
            </label>
            <label class="field"><span>Priority Tier</span>
              <select id="arQTier">
                <option value="1" selected>Tier 1 · Primary / Sub</option>
                <option value="2">Tier 2 · Paid</option>
                <option value="3">Tier 3 · Fallback</option>
              </select>
            </label>
          </div>
          ${canPaste ? `<label class="field"><span>${r.flowType === 'paste_code' ? 'Paste Code from Anthropic' : 'Waiting for automatic redirect… (or paste callback URL manually)'}</span>
            <input id="arQCode" class="mono" autocomplete="off" spellcheck="false" placeholder="${esc(placeholder)}">
          </label>` : ''}
        </form>`;
        $('#arQFootAct', m).innerHTML = `<button type="button" class="btn primary" id="arQExchBtn">${ico('check', 'sm')}Complete Connection</button>`;

        $('#arQCopyBtn', m).onclick = () => copyText(r.authUrl, 'OAuth login link copied');
        try { window.open(r.authUrl, '_blank', 'noopener,noreferrer'); } catch (_) {}

        const submitManual = async () => {
          const code = $('#arQCode', m).value.trim();
          if (!code) { toastErr('Complete login in the browser or paste code/URL first'); return; }
          const btn = $('#arQExchBtn', m);
          btn.disabled = true;
          try {
            const res = await api('/api/ai-router/oauth/exchange', {
              body: {
                flowId: activeFlow.flowId,
                code,
                label: $('#arQLabel', m).value.trim(),
                tier: parseInt($('#arQTier', m).value, 10) || 1,
              },
            });
            stopPoll();
            toast(`Connected ${res.account ? res.account.label : prov} via OAuth`);
            m.close();
            load();
          } catch (ex) { toastErr(ex); }
          btn.disabled = false;
        };
        $('#arQExchBtn', m).onclick = submitManual;
        $('#arQForm', m).onsubmit = e => { e.preventDefault(); submitManual(); };

        if (r.flowType === 'web_callback' || r.flowType === 'paste_callback') {
          poll = setInterval(async () => {
            if (!activeFlow || activeFlow.flowId !== r.flowId) return;
            try {
              const s = await api('/api/ai-router/oauth/status?flowId=' + encodeURIComponent(r.flowId));
              if (s.done) {
                stopPoll();
                if (s.error) { toastErr(s.error); }
                else if (s.account) {
                  toast(`Connected ${s.account.label} via OAuth`);
                  m.close();
                  load();
                }
              }
            } catch (_) {}
          }, 1500);
        }
      };

      try {
        if (prov === 'google' && !(st && st.googleOAuthConfigured)) {
          const webCb = (st && st.oauthCallbackUrl) || (location.origin + '/api/ai-router/oauth/callback');
          $('#arQBody', m).innerHTML = `<form class="form" id="arGSetupForm">
            <div class="note info" style="margin:0">Save your Google OAuth Client ID once on the server so <b>Connect Google</b> works in 1 click next time.</div>
            <div class="grid g2" style="gap:10px">
              <label class="field"><span>Google OAuth Client ID *</span>
                <input name="clientId" class="mono" required placeholder="xxxx.apps.googleusercontent.com">
              </label>
              <label class="field"><span>Client Secret (if Web client)</span>
                <input name="clientSecret" type="password" class="mono" autocomplete="off" placeholder="GOCSPX-... (optional for Desktop)">
              </label>
            </div>
            <label class="field"><span>Redirect Mode</span>
              <select name="redirectMode">
                <option value="web">Direct Server Callback (${esc(webCb)})</option>
                <option value="loopback">Localhost Loopback via contabo-ai-sync (http://localhost:8085/oauth2callback)</option>
              </select>
            </label>
            <div class="dim" style="font-size:12px">Authorized Redirect URI to whitelist for Direct Server Callback: <code class="mono" style="user-select:all">${esc(webCb)}</code></div>
          </form>`;
          $('#arQFootAct', m).innerHTML = `<button type="button" class="btn" id="arGUseKeyBtn">Use AI Studio API Key Instead</button> <button type="button" class="btn primary" id="arGStartBtn">Save &amp; Continue ↗</button>`;
          $('#arGUseKeyBtn', m).onclick = () => {
            m.close();
            openAccountModal({ provider: 'google', authMode: 'api_key', label: 'Gemini API Key', tier: 2, weight: 1, enabled: true });
          };
          $('#arGStartBtn', m).onclick = async () => {
            const f = $('#arGSetupForm', m);
            const cid = f.clientId.value.trim();
            const csec = f.clientSecret.value.trim();
            const rmode = f.redirectMode.value;
            if (!cid) { toastErr('Client ID is required'); return; }
            try {
              await api('/api/ai-router/google-oauth-app', { body: { clientId: cid, clientSecret: csec } });
              if (st) st.googleOAuthConfigured = true;
              await startAndShowFlow({ clientId: cid, clientSecret: csec, redirectMode: rmode });
            } catch (ex) { toastErr(ex); }
          };
          return;
        }
        await startAndShowFlow({});
      } catch (ex) {
        $('#arQBody', m).innerHTML = `<div class="note warn">${esc(ex.message || String(ex))}</div>`;
      }
    };

    $('#arQuickConnectBar').onclick = e => {
      const btn = e.target.closest('[data-quick-oauth]');
      if (!btn) return;
      openQuickOAuthModal(btn.dataset.quickOauth);
    };

    $('#arAddAccBtn').onclick = () => openAccountModal(null);
    $('#arBulkImportBtn').onclick = () => openBulkImportModal();
    $('#arAddKeyBtn').onclick = () => openKeyModal(null);
    $('#arAddComboBtn').onclick = () => openComboModal(null);

    $('#arImportLocalBtn').onclick = async () => {
      const b = $('#arImportLocalBtn');
      b.disabled = true;
      try {
        const r = await api('/api/ai-router/accounts/import-local', { body: {} });
        const sum = r.summary || {};
        if ((sum.imported || 0) + (sum.updated || 0) === 0) {
          toast('No local Claude, Codex, or Gemini CLI credentials found on this server');
        } else {
          toast(`Local CLIs synced: ${sum.imported || 0} imported, ${sum.updated || 0} updated`);
        }
        load();
      } catch (e) { toastErr(e); } finally { b.disabled = false; }
    };

    $('#arClearCdBtn').onclick = async () => {
      try {
        await api('/api/ai-router/accounts/clear-cooldown', { body: {} });
        toast('Cleared cooldowns on all accounts');
        load();
      } catch (e) { toastErr(e); }
    };

    $('#arAccBody').onchange = async e => {
      const t = e.target.closest('[data-acc-toggle]');
      if (!t) return;
      try {
        await api('/api/ai-router/accounts/toggle', { body: { id: t.dataset.accToggle, enabled: t.checked } });
        load();
      } catch (ex) { toastErr(ex); load(); }
    };
    $('#arAccBody').onclick = async e => {
      const btnTest = e.target.closest('[data-acc-test]');
      if (btnTest) {
        const id = btnTest.dataset.accTest;
        btnTest.disabled = true;
        btnTest.textContent = 'Testing…';
        try {
          const r = await api('/api/ai-router/accounts/test', { body: { id } });
          if (r.ok) {
            toast(`OK (${r.latencyMs}ms · ${r.model}): ${r.reply || 'connected'}`);
          } else {
            toast(`Test failed (${r.status || 'ERR'}): ${r.error || 'unknown error'}`, 'err');
          }
          load();
        } catch (ex) { toastErr(ex); load(); }
        return;
      }
      const btnCd = e.target.closest('[data-acc-cd]');
      if (btnCd) {
        try {
          await api('/api/ai-router/accounts/clear-cooldown', { body: { id: btnCd.dataset.accCd } });
          toast('Cooldown cleared');
          load();
        } catch (ex) { toastErr(ex); }
        return;
      }
      const btnEdit = e.target.closest('[data-acc-edit]');
      if (btnEdit) {
        const acc = (st.accounts || []).find(a => a.id === btnEdit.dataset.accEdit);
        if (acc) openAccountModal(acc);
        return;
      }
      const btnDel = e.target.closest('[data-acc-del]');
      if (btnDel) {
        const acc = (st.accounts || []).find(a => a.id === btnDel.dataset.accDel);
        if (!acc) return;
        if (!await confirmBox(`Delete account <b>${esc(acc.label)}</b> (${esc(acc.provider)}) from AI Router?`, { ok: 'Delete', danger: true })) return;
        try {
          await api('/api/ai-router/accounts/delete', { body: { id: acc.id } });
          toast('Account deleted');
          load();
        } catch (ex) { toastErr(ex); }
      }
    };

    $('#arKeyBody').onchange = async e => {
      const t = e.target.closest('[data-key-toggle]');
      if (!t) return;
      try {
        await api('/api/ai-router/keys/toggle', { body: { id: t.dataset.keyToggle, enabled: t.checked } });
        load();
      } catch (ex) { toastErr(ex); load(); }
    };
    $('#arKeyBody').onclick = async e => {
      const btnRev = e.target.closest('[data-key-reveal]');
      if (btnRev) {
        const id = btnRev.dataset.keyReveal;
        if (revealedKeys.has(id)) revealedKeys.delete(id);
        else revealedKeys.add(id);
        renderKeys();
        return;
      }
      const btnCopy = e.target.closest('[data-key-copy]');
      if (btnCopy) {
        const k = (st.apiKeys || []).find(x => x.id === btnCopy.dataset.keyCopy);
        if (k) copyText(k.key, `Copied API key "${k.name}"`);
        return;
      }
      const btnEdit = e.target.closest('[data-key-edit]');
      if (btnEdit) {
        const k = (st.apiKeys || []).find(x => x.id === btnEdit.dataset.keyEdit);
        if (k) openKeyModal(k);
        return;
      }
      const btnDel = e.target.closest('[data-key-del]');
      if (btnDel) {
        const k = (st.apiKeys || []).find(x => x.id === btnDel.dataset.keyDel);
        if (!k) return;
        if (!await confirmBox(`Delete API key <b>${esc(k.name)}</b>? Clients using it will immediately lose access.`, { ok: 'Delete Key', danger: true })) return;
        try {
          await api('/api/ai-router/keys/delete', { body: { id: k.id } });
          toast('API key deleted');
          load();
        } catch (ex) { toastErr(ex); }
      }
    };

    $('#arComboBody').onclick = async e => {
      const btnEdit = e.target.closest('[data-combo-edit]');
      if (btnEdit) {
        const c = (st.combos || []).find(x => x.id === btnEdit.dataset.comboEdit);
        if (c) openComboModal(c);
        return;
      }
      const btnDel = e.target.closest('[data-combo-del]');
      if (btnDel) {
        const c = (st.combos || []).find(x => x.id === btnDel.dataset.comboDel);
        if (!c) return;
        if (!await confirmBox(`Delete combo <code class="mono">${esc(c.name)}</code>?`, { ok: 'Delete', danger: true })) return;
        try {
          await api('/api/ai-router/combos/delete', { body: { id: c.id } });
          toast('Combo deleted');
          load();
        } catch (ex) { toastErr(ex); }
      }
    };

    $('#arTestForm').onsubmit = async e => {
      e.preventDefault();
      const btn = $('#arTestRunBtn');
      const out = $('#arTestOut');
      btn.disabled = true;
      out.classList.remove('hidden');
      out.textContent = 'Routing test prompt…';
      try {
        const r = await api('/api/ai-router/test-chat', {
          body: {
            model: $('#arTestModel').value.trim() || 'auto',
            prompt: $('#arTestPrompt').value.trim(),
          },
        });
        if (r.ok) {
          out.textContent = `[OK · ${r.provider} / ${r.accountLabel} · ${r.model} · ${r.latencyMs}ms · ${r.attempts} attempt(s) · ${r.inputTokens}/${r.outputTokens} tok]\n\n${r.reply}`;
        } else {
          out.textContent = `[FAILED · ${r.attempts || 0} attempt(s) · ${r.latencyMs || 0}ms]\n${r.error || 'Unknown error'}`;
        }
        load();
      } catch (ex) {
        out.textContent = 'Error: ' + (ex.message || String(ex));
      } finally {
        btn.disabled = false;
      }
    };

    $('#arClearLogsBtn').onclick = async () => {
      try {
        await api('/api/ai-router/logs/clear', { body: {} });
        toast('Cleared request logs');
        load();
      } catch (e) { toastErr(e); }
    };

    every(15000, () => load());
  },
};
