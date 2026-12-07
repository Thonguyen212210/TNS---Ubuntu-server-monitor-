'use strict';
/* AI CLI Quota & Per-Project Token Cost Tracker (claude, claude2, agy). Depends on app.js & pages.js. */

pages.ai = {
  title: 'AI Quota & Token Cost',
  sub: 'Live rate-limit quotas and real pay-as-you-go API token cost across all projects (claude, claude2, agy)',
  mount(v) {
    v.innerHTML = `
      <div class="row" style="margin-bottom:16px;justify-content:space-between">
        <div id="aiRecWrap" style="flex:1;min-width:260px"></div>
        <div class="row" style="gap:8px">
          <div class="seg" id="aiCurSeg">
            <button type="button" data-cur="USD">USD</button>
            <button type="button" data-cur="VND">VND</button>
            <button type="button" data-cur="AUD">AUD</button>
          </div>
          <span class="badge ok" id="aiAutoBadge" title="Local tokens live; external quota APIs cached 10m with automatic 429 cooldown">● Cache 10m</span>
          <button class="btn sm" id="aiMacSyncBtn" title="Trigger all connected Macs to push Claude project tokens now">${ico('refresh', 'sm')}<span>Sync Macs</span><span class="badge" id="aiMacCntBadge" style="margin-left:4px;font-size:10.5px">0</span></button>
          <button class="btn sm" id="aiMacSetupBtn" title="View synced Macs &amp; copy 1-line macOS sync agent installer">${ico('plus', 'sm')}Macs</button>
          <button class="btn sm" id="aiBillingBtn">${ico('edit', 'sm')}Rates &amp; Budget</button>
          <a class="btn sm" href="#/ai-router" title="Open multi-account AI Router (9Router)">${ico('route', 'sm')}AI Router</a>
          <button class="btn sm primary" id="aiSyncBtn">${ico('refresh', 'sm')}Sync Now</button>
        </div>
      </div>

      <div class="grid g4">
        <div class="card stat"><div class="k">Today Token Cost</div><div class="v acc" id="aiKpiToday">—</div><div class="m-sub" id="aiKpiTodaySub">—</div></div>
        <div class="card stat"><div class="k">30-Day Token Cost</div><div class="v ok" id="aiKpi30d">—</div><div class="m-sub" id="aiKpi30dSub">—</div></div>
        <div class="card stat"><div class="k">All-Time Token Cost</div><div class="v" id="aiKpiAll">—</div><div class="m-sub" id="aiKpiAllSub">—</div></div>
        <div class="card stat"><div class="k">Tightest Live Quota</div><div class="v" id="aiKpiPeak">—</div><div class="m-sub" id="aiKpiPeakSub">—</div></div>
      </div>

      <div class="grid g3 mt" id="aiAccounts"></div>

      <div class="card mt">
        <div class="card-h">
          <span class="card-t">Token Cost by Project</span>
          <span class="card-sub" id="aiProjSub">—</span>
          <span class="sp"></span>
          <div class="search">${ico('search')}<input id="aiProjSearch" placeholder="Search project, path, model…" style="width:210px"></div>
          <div class="seg" id="aiProjFilter"></div>
        </div>
        <div class="tbl-wrap" style="max-height:420px">
          <table class="tbl">
            <thead>
              <tr>
                <th>Project</th>
                <th>Account</th>
                <th class="num">Sessions</th>
                <th class="num">Input + Write</th>
                <th class="num">Cache Read</th>
                <th class="num">Output</th>
                <th class="num">30d Cost</th>
                <th class="num">All-Time Cost</th>
                <th>Last Active</th>
              </tr>
            </thead>
            <tbody id="aiProjBody"></tbody>
          </table>
        </div>
      </div>

      <div class="grid g-main mt">
        <div class="card">
          <div class="card-h">
            <span class="card-t" id="aiChartTitle">14-Day Token Cost</span>
            <span class="sp"></span>
            <span class="legend" id="aiChartLeg"></span>
            <div class="seg" id="aiChartMode">
              <button type="button" data-m="cost">14d Token Cost</button>
              <button type="button" data-m="quota">24h Quota %</button>
            </div>
          </div>
          <div class="chart" id="aiChart" style="height:210px"></div>
        </div>
        <div class="card">
          <div class="card-h"><span class="card-t">Account Token &amp; Wallet Summary</span><span class="sp"></span><span id="aiBudgetBadge"></span></div>
          <div class="tbl-wrap" style="max-height:240px">
            <table class="tbl">
              <thead><tr><th>Account</th><th class="num">30d Tokens</th><th class="num">30d API Cost</th><th class="num">Extra Wallet</th></tr></thead>
              <tbody id="aiLedgerBody"></tbody>
            </table>
          </div>
        </div>
      </div>

      <div class="grid g2 mt">
        <div class="card">
          <div class="card-h"><span class="card-t">Usage by Model</span><span class="sp"></span><span class="card-sub" id="aiModSub"></span></div>
          <div class="tbl-wrap" style="max-height:320px">
            <table class="tbl">
              <thead><tr><th>Model</th><th>Account</th><th class="num">Input / Cache</th><th class="num">Output</th><th class="num">API Cost</th></tr></thead>
              <tbody id="aiModBody"></tbody>
            </table>
          </div>
        </div>
        <div class="card">
          <div class="card-h"><span class="card-t">Recent Sessions</span><span class="sp"></span><span class="card-sub" id="aiSesSub"></span></div>
          <div class="tbl-wrap" style="max-height:320px">
            <table class="tbl">
              <thead><tr><th>Account</th><th>Project / Model</th><th class="num">Tokens</th><th class="num">API Cost</th><th>When</th></tr></thead>
              <tbody id="aiSesBody"></tbody>
            </table>
          </div>
        </div>
      </div>`;

    let rep = null;
    let chartMode = null;
    let projFilter = 'all';
    let projQ = '';

    const fmtTok = n => {
      n = Number(n || 0);
      if (n >= 1e9) return (n / 1e9).toFixed(2) + 'B';
      if (n >= 1e6) return (n / 1e6).toFixed(2) + 'M';
      if (n >= 1e3) return (n / 1e3).toFixed(1) + 'K';
      return String(Math.round(n));
    };
    const sumTok = t => !t ? 0 : (t.inputTokens || 0) + (t.outputTokens || 0) + (t.cacheCreationTokens || 0) + (t.cacheReadTokens || 0);

    const toUSD = (amt, cur, b) => {
      amt = Number(amt || 0);
      if (!amt) return 0;
      if (!cur || cur === 'USD') return amt;
      if (cur === 'AUD') return amt / (b.audPerUsd || 1.55);
      if (cur === 'VND') return amt / (b.vndPerUsd || 25400);
      return amt;
    };
    const fromUSD = (usd, cur, b) => {
      usd = Number(usd || 0);
      if (!cur || cur === 'USD') return usd;
      if (cur === 'AUD') return usd * (b.audPerUsd || 1.55);
      if (cur === 'VND') return usd * (b.vndPerUsd || 25400);
      return usd;
    };
    const fmtMoney = (amt, cur) => {
      amt = Number(amt || 0);
      if (cur === 'VND') return Math.round(amt).toLocaleString('en-US') + ' ₫';
      const digits = Math.abs(amt) > 0 && Math.abs(amt) < 0.1 ? 4 : 2;
      const sym = cur === 'AUD' ? 'A$' : '$';
      return sym + amt.toLocaleString('en-US', { minimumFractionDigits: digits, maximumFractionDigits: digits });
    };

    const fmtCountdown = iso => {
      if (!iso) return '';
      const diff = Math.max(0, Math.floor((new Date(iso).getTime() - Date.now()) / 1000));
      if (!diff) return 'resetting';
      const d = Math.floor(diff / 86400);
      const h = Math.floor((diff % 86400) / 3600);
      const m = Math.floor((diff % 3600) / 60);
      if (d > 0) return `↻ ${d}d ${h}h`;
      if (h > 0) return `↻ ${h}h ${pad2(m)}m`;
      return `↻ ${m}m`;
    };

    const sevCls = u => u >= 90 ? 'bad' : u >= 75 ? 'warn' : '';
    const sevBadge = (u, sev) => (sev === 'critical' || u >= 90) ? 'bad' : (sev === 'warning' || u >= 75) ? 'warn' : 'ok';

    const chart = new Chart($('#aiChart'), {
      type: 'bar',
      fmt: (v, tip) => {
        if (chartMode === 'quota') return tip ? v.toFixed(1) + '%' : Math.round(v) + '%';
        const b = (rep && rep.billing) || { displayCurrency: 'USD', vndPerUsd: 25400, audPerUsd: 1.55 };
        const cur = b.displayCurrency || 'USD';
        const val = fromUSD(v, cur, b);
        if (cur === 'VND') return tip ? fmtMoney(val, 'VND') : Math.round(val / 1000) + 'k₫';
        return tip ? fmtMoney(val, cur) : (cur === 'AUD' ? 'A$' : '$') + val.toFixed(val < 1 ? 2 : 0);
      },
      xfmt: t => {
        const d = new Date(t);
        return chartMode === 'quota' ? fmtClock(d) : `${pad2(d.getDate())}/${pad2(d.getMonth() + 1)}`;
      },
      tipTime: t => {
        const d = new Date(t);
        return chartMode === 'quota' ? fmtDT(t) : d.toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' });
      },
      series: [{ key: 'cost', color: 'var(--c1)', label: 'Token Cost' }],
    });

    const renderProjects = () => {
      if (!rep) return;
      const b = rep.billing || { displayCurrency: 'USD', vndPerUsd: 25400, audPerUsd: 1.55 };
      const dispCur = b.displayCurrency || 'USD';
      const all = rep.projects || [];
      const rows = all.filter(p => {
        if (projFilter !== 'all' && p.toolId !== projFilter) return false;
        if (!projQ) return true;
        return (p.project + ' ' + p.path + ' ' + p.toolId + ' ' + p.host + ' ' + (p.models || []).join(' ')).toLowerCase().includes(projQ);
      });

      const totAllUSD = rows.reduce((s, p) => s + (p.costUsd || 0), 0);
      const tot30USD = rows.reduce((s, p) => s + (p.month30dCostUsd || 0), 0);
      const totInWr = rows.reduce((s, p) => s + (p.inputTokens || 0) + (p.cacheCreationTokens || 0), 0);
      const totRd = rows.reduce((s, p) => s + (p.cacheReadTokens || 0), 0);
      const totOut = rows.reduce((s, p) => s + (p.outputTokens || 0), 0);
      const totSes = rows.reduce((s, p) => s + (p.sessions || 0), 0);
      $('#aiProjSub').textContent = `${rows.length} projects · ${totSes} sessions · Total ${fmtMoney(fromUSD(totAllUSD, dispCur, b), dispCur)}`;

      if (!rows.length) {
        $('#aiProjBody').innerHTML = `<tr><td colspan="9" class="empty">No matching project token logs found.</td></tr>`;
        return;
      }

      $('#aiProjBody').innerHTML = rows.map(p => `<tr>
        <td>
          <div><b>${esc(p.project)}</b> ${p.host ? `<span class="badge" style="font-size:10.5px">${esc(p.host)}</span>` : ''}</div>
          <div class="dim mono trunc" style="font-size:11px;max-width:300px" title="${esc(p.path)}">${esc(p.path)}</div>
        </td>
        <td>
          <span class="badge acc">${esc(p.toolId)}</span>
          ${p.email ? `<div class="dim mono trunc" style="font-size:10.5px;max-width:160px" title="${esc(p.email)}">${esc(p.email)}</div>` : ''}
        </td>
        <td class="num mono">${p.sessions}<div class="dim" style="font-size:11px">${p.messages} msgs</div></td>
        <td class="num mono dim">${fmtTok((p.inputTokens || 0) + (p.cacheCreationTokens || 0))}</td>
        <td class="num mono dim">${fmtTok(p.cacheReadTokens || 0)}</td>
        <td class="num mono">${fmtTok(p.outputTokens || 0)}</td>
        <td class="num mono">${esc(fmtMoney(fromUSD(p.month30dCostUsd || 0, dispCur, b), dispCur))}</td>
        <td class="num mono"><b style="color:var(--accent)">${esc(fmtMoney(fromUSD(p.costUsd || 0, dispCur, b), dispCur))}</b></td>
        <td class="dim" style="white-space:nowrap">${p.lastUsedAt && !p.lastUsedAt.startsWith('0001-') ? fmtAgo(p.lastUsedAt) : '—'}</td>
      </tr>`).join('') + `<tr style="background:var(--panel-2)">
        <td><b>Total (${rows.length} projects)</b></td>
        <td></td>
        <td class="num mono"><b>${totSes}</b></td>
        <td class="num mono"><b>${fmtTok(totInWr)}</b></td>
        <td class="num mono"><b>${fmtTok(totRd)}</b></td>
        <td class="num mono"><b>${fmtTok(totOut)}</b></td>
        <td class="num mono"><b>${esc(fmtMoney(fromUSD(tot30USD, dispCur, b), dispCur))}</b></td>
        <td class="num mono" style="color:var(--accent)"><b>${esc(fmtMoney(fromUSD(totAllUSD, dispCur, b), dispCur))}</b></td>
        <td></td>
      </tr>`;
    };

    const render = () => {
      if (!rep) return;
      const b = rep.billing || { displayCurrency: 'USD', vndPerUsd: 25400, audPerUsd: 1.55, plans: [] };
      const dispCur = b.displayCurrency || 'USD';
      $$('#aiCurSeg button').forEach(btn => btn.classList.toggle('on', btn.dataset.cur === dispCur));

      if (!rep.available) {
        $('#aiRecWrap').innerHTML = `<div class="note info" style="margin:0">No AI CLIs detected on this server yet.</div>`;
        $('#aiAccounts').innerHTML = '';
        return;
      }

      const hostsTxt = (rep.syncedHosts || []).length ? ` · hosts: ${rep.syncedHosts.join(', ')}` : '';
      $('#aiRecWrap').innerHTML = rep.recommendation
        ? `<div class="note info" style="margin:0">${esc(rep.recommendation)} <span class="dim" style="font-size:12px">· synced ${fmtAgo(rep.updatedAt)}${esc(hostsTxt)}</span></div>`
        : '';

      const anyRL = (rep.accounts || []).some(a => a.rateLimited);
      const ab = $('#aiAutoBadge');
      if (ab) {
        ab.className = 'badge ' + (anyRL ? 'warn' : 'ok');
        ab.textContent = anyRL ? '● Cooldown' : '● Cache 10m';
        ab.title = anyRL
          ? 'Rate-limited by upstream API; preserving last-known quota windows until Retry-After expires'
          : 'Live local & Mac token costs · external quota API cached 10m to prevent 429 rate limits';
      }

      const mb = $('#aiMacCntBadge');
      if (mb) {
        const oc = rep.onlineMacs || 0;
        mb.textContent = String(oc);
        mb.className = 'badge ' + (oc > 0 ? 'ok' : '');
        mb.title = oc > 0 ? `${oc} Mac agent(s) online & ready` : 'No live Mac agents connected';
      }

      const accounts = rep.accounts || [];
      let totalTodayUSD = 0, totalTodayTok = 0;
      let total30USD = 0, total30Tok = 0;
      let totalAllUSD = 0, totalAllTok = 0;
      let peak = null;

      accounts.forEach(a => {
        totalTodayUSD += (a.today && a.today.costUsd) || 0;
        totalTodayTok += sumTok(a.today);
        total30USD += (a.month30d && a.month30d.costUsd) || 0;
        total30Tok += sumTok(a.month30d);
        totalAllUSD += (a.allTime && a.allTime.costUsd) || 0;
        totalAllTok += sumTok(a.allTime);
        (a.windows || []).forEach(w => {
          if (!peak || w.usedPct > peak.usedPct) {
            peak = { id: a.id, label: w.label, usedPct: w.usedPct, resetsAt: w.resetsAt };
          }
        });
      });

      $('#aiKpiToday').textContent = fmtMoney(fromUSD(totalTodayUSD, dispCur, b), dispCur);
      $('#aiKpiTodaySub').textContent = `${fmtTok(totalTodayTok)} tokens today`;

      $('#aiKpi30d').textContent = fmtMoney(fromUSD(total30USD, dispCur, b), dispCur);
      $('#aiKpi30dSub').textContent = `${fmtTok(total30Tok)} tokens (last 30 days)`;

      $('#aiKpiAll').textContent = fmtMoney(fromUSD(totalAllUSD, dispCur, b), dispCur);
      const totalProj = (rep.projects || []).length;
      const totalSes = accounts.reduce((s, a) => s + (a.sessionsCount || 0), 0);
      $('#aiKpiAllSub').textContent = `${totalProj} projects · ${totalSes} sessions · ${fmtTok(totalAllTok)} tok`;

      if (peak) {
        const pEl = $('#aiKpiPeak');
        pEl.textContent = peak.usedPct.toFixed(peak.usedPct < 10 ? 1 : 0) + '%';
        pEl.className = 'v ' + (peak.usedPct >= 90 ? 'bad' : peak.usedPct >= 75 ? 'warn' : 'ok');
        $('#aiKpiPeakSub').textContent = `${peak.id} · ${peak.label} ${fmtCountdown(peak.resetsAt)}`.trim();
      } else {
        $('#aiKpiPeak').textContent = '—';
        $('#aiKpiPeakSub').textContent = 'No live quota windows';
      }

      // Account filter buttons for Projects table
      const filterOpts = [['all', 'All'], ...accounts.filter(a => a.kind === 'claude').map(a => [a.id, a.id])];
      $('#aiProjFilter').innerHTML = filterOpts.map(([k, lbl]) =>
        `<button type="button" data-pf="${esc(k)}" class="${projFilter === k ? 'on' : ''}">${esc(lbl)}</button>`).join('');

      // Per-CLI account cards
      $('#aiAccounts').innerHTML = accounts.map(a => {
        const winHTML = (a.windows || []).map(w => {
          const pct = clamp(w.usedPct, 0, 100);
          const left = clamp(w.remainingPct, 0, 100);
          const rst = fmtCountdown(w.resetsAt);
          return `<div class="ai-qrow">
            <div class="ai-qtop">
              <span><b>${esc(w.label)}</b> <span class="dim mono" style="font-size:11.5px">${rst ? esc(rst) : ''}</span></span>
              <span class="mono"><b>${pct.toFixed(pct < 10 && pct > 0 ? 1 : 0)}%</b> <span class="dim">used · ${left.toFixed(0)}% left</span></span>
            </div>
            <div class="meter"><i class="${sevCls(pct)}" style="width:${pct}%"></i></div>
          </div>`;
        }).join('') || `<div class="empty" style="padding:14px">${esc(a.liveError || 'No live quota windows')}</div>`;

        const bd = a.breakdown || [];
        const bdColors = ['var(--c1)', 'var(--c2)', 'var(--c3)', 'var(--okc)'];
        const bdHTML = bd.length ? `<div class="mt" style="margin-top:14px">
          <div class="ai-qtop"><span class="dim" style="font-size:12px">7-Day Quota Breakdown</span><span class="dim mono" style="font-size:11.5px">${bd.map(r => `${esc(r.name)} ${r.percentOfLimit}%`).join(' · ')}</span></div>
          <div class="ai-bbar">${bd.map((r, i) => `<i title="${esc(r.name)}: ${r.sharePct}% share (${r.percentOfLimit}% of limit)" style="width:${clamp(r.sharePct, 0, 100)}%;background:${bdColors[i % bdColors.length]}"></i>`).join('')}</div>
        </div>` : '';

        const tDay = fmtMoney(fromUSD((a.today && a.today.costUsd) || 0, dispCur, b), dispCur);
        const t30 = fmtMoney(fromUSD((a.month30d && a.month30d.costUsd) || 0, dispCur, b), dispCur);
        const tAll = fmtMoney(fromUSD((a.allTime && a.allTime.costUsd) || 0, dispCur, b), dispCur);
        const spendTxt = a.spend
          ? `${a.spend.used.toFixed(2)} / ${a.spend.limit.toFixed(0)} ${a.spend.currency}` + (a.spend.enabled ? ' (On)' : ' (Off)')
          : '—';
        const maxWin = (a.windows || []).reduce((m, w) => Math.max(m, w.usedPct || 0), 0);
        const retryIn = a.quotaRetryAt ? fmtCountdown(a.quotaRetryAt).replace(/^resets\s*/i, 'retry ') : '';
        const badgeCls = a.rateLimited ? 'warn' : !a.liveOk ? 'warn' : a.quotaStale ? 'warn' : sevBadge(maxWin);
        const badgeTxt = a.rateLimited
          ? (retryIn ? `Cooldown · ${retryIn}` : 'Cooldown')
          : !a.liveOk
            ? 'Offline'
            : a.quotaStale
              ? 'Cached'
              : (maxWin >= 90 ? 'Near Limit' : maxWin >= 75 ? 'High' : 'Healthy');
        const staleBanner = (a.windows || []).length && (a.rateLimited || a.liveError)
          ? `<div class="dim" style="font-size:11.5px;margin-top:8px;color:var(--warn)">${esc(a.liveError || 'Showing last cached quota')}</div>`
          : '';

        return `<div class="card ai-acct">
          <div class="card-h">
            ${ico(a.kind === 'agy' ? 'cloud' : 'ai')}
            <div style="min-width:0;flex:1">
              <div class="row" style="gap:6px"><span class="card-t" style="font-size:16px">${esc(a.label)}</span><span class="badge">${esc(a.planLabel || a.plan || a.kind)}</span></div>
              <div class="dim mono trunc" style="font-size:11.5px;margin-top:2px" title="${esc(a.email || a.configDir || '')}">${esc(a.email || a.configDir || 'Local CLI')}</div>
            </div>
            <span class="badge ${badgeCls}">${badgeTxt}</span>
          </div>
          ${a.activeModel ? `<div class="dim mono" style="font-size:12px;margin-bottom:4px">Model: <b>${esc(a.activeModel)}</b></div>` : ''}
          ${winHTML}${staleBanner}${bdHTML}
          <dl class="kv ai-acct-foot" style="margin-top:16px;font-size:13px">
            ${a.kind === 'agy' ? `
              <dt>Token Cost</dt><dd class="dim">Quota-only CLI (no per-turn token log)</dd>
              <dt>Conversations</dt><dd>${a.conversations || 0}</dd>
            ` : `
              <dt>Today Cost</dt><dd><b>${esc(tDay)}</b> <span class="dim">(${fmtTok(sumTok(a.today))} tok)</span></dd>
              <dt>30d / All-Time</dt><dd><b>${esc(t30)}</b> <span class="dim">/ ${esc(tAll)}</span></dd>
              <dt>Projects</dt><dd>${a.projectsCount || 0} projects · ${a.sessionsCount || 0} sessions${(a.syncedHosts || []).length ? ` <span class="dim">(${esc(a.syncedHosts.join(', '))})</span>` : ''}</dd>
              <dt>Extra Wallet</dt><dd>${esc(spendTxt)}</dd>
            `}
          </dl>
        </div>`;
      }).join('');

      renderProjects();

      // Chart: default to 14d Token Spend whenever project token logs exist, or 24h Quota Trend otherwise
      if (!chartMode) {
        const hasSpend = (rep.daily || []).some(pt => (pt.costUsd || 0) > 0);
        chartMode = hasSpend ? 'cost' : 'quota';
      }
      $$('#aiChartMode button').forEach(btn => btn.classList.toggle('on', btn.dataset.m === chartMode));
      const colors = ['var(--c1)', 'var(--c2)', 'var(--c3)', 'var(--okc)', 'var(--warnc)'];
      if (chartMode === 'quota') {
        chart.o.type = 'line';
        chart.o.max = 100;
        $('#aiChartTitle').textContent = '24h Quota Utilization Trend';
        const qPts = rep.quotaHistory || [];
        const keys = [...new Set(qPts.flatMap(pt => Object.keys(pt.values || {})))].filter(k => k.endsWith('5h') || !qPts.some(p => p.values && p.values[k.replace('7d', '5h')]));
        const pickKeys = keys.slice(0, 4);
        if (pickKeys.length > 0) {
          chart.o.series = pickKeys.map((k, idx) => ({ key: k, color: colors[idx % colors.length], label: k }));
          $('#aiChartLeg').innerHTML = chart.o.series.map(se => `<span><i style="background:${se.color}"></i>${esc(se.label)}</span>`).join('');
          chart.set(qPts.map(pt => Object.assign({ t: pt.t }, pt.values)));
        } else {
          chart.o.series = [{ key: 'v', color: 'var(--c1)', label: 'Quota %' }];
          $('#aiChartLeg').innerHTML = '';
          chart.set([]);
        }
      } else {
        chart.o.type = 'bar';
        chart.o.max = null;
        $('#aiChartTitle').textContent = '14-Day Token Cost';
        const toolIds = [...new Set((rep.daily || []).flatMap(pt => Object.keys(pt.byTool || {})))];
        if (toolIds.length > 0) {
          chart.o.series = toolIds.map((id, idx) => ({ key: id, color: colors[idx % colors.length], label: id }));
          $('#aiChartLeg').innerHTML = chart.o.series.map(se => `<span><i style="background:${se.color}"></i>${esc(se.label)}</span>`).join('');
          chart.set((rep.daily || []).map(pt => {
            const row = { t: new Date(pt.date + 'T12:00:00').getTime() };
            toolIds.forEach(id => { row[id] = (pt.byTool && pt.byTool[id]) || 0; });
            return row;
          }));
        } else {
          chart.o.series = [{ key: 'cost', color: 'var(--c1)', label: 'Token Cost' }];
          $('#aiChartLeg').innerHTML = '';
          chart.set((rep.daily || []).map(pt => ({ t: new Date(pt.date + 'T12:00:00').getTime(), cost: pt.costUsd || 0 })));
        }
      }

      // Account Token & Wallet Summary table
      if (b.monthlyBudget > 0) {
        const bp = fromUSD(total30USD, dispCur, b) / b.monthlyBudget * 100;
        $('#aiBudgetBadge').innerHTML = `<span class="badge ${bp >= 100 ? 'bad' : bp >= 80 ? 'warn' : 'ok'}">${bp.toFixed(0)}% of ${esc(fmtMoney(b.monthlyBudget, dispCur))} 30d target</span>`;
      } else {
        $('#aiBudgetBadge').innerHTML = `<span class="badge acc">${esc(dispCur)}</span>`;
      }
      let totalExtraUSD = 0;
      $('#aiLedgerBody').innerHTML = accounts.filter(a => a.kind === 'claude' || sumTok(a.allTime) > 0).map(a => {
        const eUSD = a.spend ? toUSD(a.spend.used, a.spend.currency || 'USD', b) : 0;
        totalExtraUSD += eUSD;
        return `<tr>
          <td><b>${esc(a.id)}</b><div class="dim mono" style="font-size:11px">${esc(a.email || a.planLabel || '')}</div></td>
          <td class="num mono dim">${fmtTok(sumTok(a.month30d))}</td>
          <td class="num mono"><b>${esc(fmtMoney(fromUSD((a.month30d && a.month30d.costUsd) || 0, dispCur, b), dispCur))}</b></td>
          <td class="num mono">${esc(fmtMoney(fromUSD(eUSD, dispCur, b), dispCur))}</td>
        </tr>`;
      }).join('') + `<tr style="background:var(--panel-2)">
        <td><b>Total (30d Token Value)</b></td>
        <td class="num mono"><b>${fmtTok(total30Tok)}</b></td>
        <td class="num mono" style="color:var(--accent)"><b>${esc(fmtMoney(fromUSD(total30USD, dispCur, b), dispCur))}</b></td>
        <td class="num mono"><b>${esc(fmtMoney(fromUSD(totalExtraUSD, dispCur, b), dispCur))}</b></td>
      </tr>`;

      // Models & Sessions tables
      const mods = rep.models || [];
      $('#aiModSub').textContent = mods.length ? `${mods.length} models` : 'No logs yet';
      $('#aiModBody').innerHTML = mods.map(m => `<tr>
        <td class="mono"><b>${esc(m.model)}</b></td>
        <td><span class="badge">${esc(m.toolId)}</span></td>
        <td class="num mono dim">${fmtTok(m.inputTokens)} / ${fmtTok((m.cacheReadTokens || 0) + (m.cacheCreationTokens || 0))}</td>
        <td class="num mono">${fmtTok(m.outputTokens)}</td>
        <td class="num mono"><b>${esc(fmtMoney(fromUSD(m.costUsd, dispCur, b), dispCur))}</b></td>
      </tr>`).join('') || `<tr><td colspan="5" class="empty">No token logs collected yet.</td></tr>`;

      const ses = rep.sessions || [];
      $('#aiSesSub').textContent = ses.length ? `Latest ${ses.length} sessions` : '';
      $('#aiSesBody').innerHTML = ses.map(s => `<tr>
        <td><span class="badge acc">${esc(s.toolId)}</span>${s.host ? `<div class="dim mono" style="font-size:10.5px">${esc(s.host)}</div>` : ''}</td>
        <td><div class="trunc" style="max-width:210px" title="${esc(s.path || s.project)}"><b>${esc(s.project || '—')}</b><div class="dim mono" style="font-size:11px">${esc(s.model || '')}</div></div></td>
        <td class="num mono">${fmtTok(s.tokens)}</td>
        <td class="num mono"><b>${esc(fmtMoney(fromUSD(s.costUsd, dispCur, b), dispCur))}</b></td>
        <td class="dim" style="white-space:nowrap">${s.updatedAt && !s.updatedAt.startsWith('0001-') ? fmtAgo(s.updatedAt) : '—'}</td>
      </tr>`).join('') || `<tr><td colspan="5" class="empty">No sessions collected yet.</td></tr>`;
    };

    const load = async (force = false) => {
      try {
        rep = await api('/api/ai/usage' + (force ? '?refresh=1' : ''));
        render();
        if (force) {
          const rl = (rep.accounts || []).filter(a => a.rateLimited).map(a => a.id);
          toast(rl.length
            ? `Refreshed tokens; ${rl.join(', ')} in 429 cooldown (using cached quota)`
            : 'Synced live AI quotas & token usage');
        }
      } catch (e) { toastErr(e); }
    };

    const copyCmd = async (txt) => {
      try {
        if (navigator.clipboard && navigator.clipboard.writeText) {
          await navigator.clipboard.writeText(txt);
          toast('Copied macOS install command');
          return;
        }
      } catch (_) {}
      const ta = document.createElement('textarea');
      ta.value = txt;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      try { document.execCommand('copy'); toast('Copied macOS install command'); } catch (_) { toastErr('Copy failed — select manually'); }
      ta.remove();
    };

    const openMacSyncModal = async (notice = '') => {
      const m = openModal({
        title: 'Mac Sync Agents',
        body: `<div id="aiMacModalBody"><div class="dim" style="padding:14px">Loading Mac agents…</div></div>`,
        foot: `<button class="btn" data-close>Close</button><button class="btn primary" id="aiMacModalSyncBtn">${ico('refresh', 'sm')}Trigger All Macs Now</button>`,
      });
      const dispCur = (rep && rep.billing && rep.billing.displayCurrency) || 'USD';
      const billCfg = (rep && rep.billing) || { displayCurrency: 'USD', vndPerUsd: 25400, audPerUsd: 1.55 };
      const drawModal = (d, extraNote = '') => {
        const macs = d.macs || [];
        const rows = macs.map(h => {
          const st = h.online
            ? `<span class="badge ok">● Online</span>`
            : `<span class="badge">Offline</span>`;
          const meta = [h.os, h.arch, h.version].filter(Boolean).join(' · ') || 'macOS';
          const lastSync = h.lastSyncedAt ? fmtAgo(h.lastSyncedAt) : '—';
          return `<tr>
            <td><b>${esc(h.host)}</b><div class="dim mono" style="font-size:11px">${esc(meta)}</div></td>
            <td>${st}</td>
            <td class="num mono">${h.projectsCount || 0} <span class="dim">/ ${h.sessionsCount || 0}</span></td>
            <td class="num mono"><b>${esc(fmtMoney(fromUSD(h.costUsd || 0, dispCur, billCfg), dispCur))}</b></td>
            <td class="dim" style="white-space:nowrap">${esc(lastSync)}</td>
          </tr>`;
        }).join('') || `<tr><td colspan="5" class="empty">No Macs synced yet. Run the 1-line command below on your Mac.</td></tr>`;

        const warnNoBin = (!d.hasDarwinArm64 && !d.hasDarwinAmd64)
          ? `<div class="note warn" style="margin-bottom:10px">Server missing macOS binary under <span class="mono">/var/lib/tns/bin/</span>.</div>` : '';
        const topNote = (extraNote || notice)
          ? `<div class="note info" style="margin-bottom:10px">${esc(extraNote || notice)}</div>` : '';

        $('#aiMacModalBody', m).innerHTML = `
          ${topNote}${warnNoBin}
          <div class="t-wrap" style="max-height:240px;overflow:auto;margin-bottom:14px">
            <table class="tbl">
              <thead><tr><th>Mac Host</th><th>Agent</th><th class="num">Proj / Ses</th><th class="num">Token Cost</th><th>Last Synced</th></tr></thead>
              <tbody>${rows}</tbody>
            </table>
          </div>
          <div style="border-top:1px solid var(--line);padding-top:12px">
            <div class="row" style="justify-content:space-between;margin-bottom:6px">
              <b>Connect / Sync Any Mac (1-Line Terminal Installer)</b>
              <button type="button" class="btn sm" id="aiCopyMacCmdBtn">${ico('edit', 'sm')}Copy Command</button>
            </div>
            <div class="dim" style="font-size:12px;margin-bottom:8px">Installs background LaunchAgent (<span class="mono">~/.local/bin/contabo-ai-sync</span>) on Apple Silicon or Intel Mac: pushes local Claude projects every 5m &amp; wakes up immediately when clicking <b>Sync Macs</b>.</div>
            <pre class="mono" id="aiMacCmdPre" style="margin:0;padding:10px;border-radius:8px;background:var(--panel-2);border:1px solid var(--line);overflow:auto;font-size:11.5px;white-space:pre-wrap;word-break:break-all">${esc(d.installCmd || 'Ingest key unavailable')}</pre>
          </div>`;

        const cpBtn = $('#aiCopyMacCmdBtn', m);
        if (cpBtn && d.installCmd) {
          cpBtn.onclick = () => copyCmd(d.installCmd);
        }
      };

      try {
        const d = await api('/api/ai/macs');
        drawModal(d);
        $('#aiMacModalSyncBtn', m).onclick = async () => {
          const btn = $('#aiMacModalSyncBtn', m);
          btn.disabled = true;
          try {
            const res = await api('/api/ai/sync-macs?waitMs=2500', { body: {} });
            const latest = await api('/api/ai/macs');
            drawModal(latest, res.onlineCount > 0
              ? `Triggered ${res.onlineCount} online Mac(s) — ${res.syncedCount} pushed fresh tokens.`
              : 'Signal sent (0 online Macs listening right now).');
            await load(false);
          } catch (ex) { toastErr(ex); }
          btn.disabled = false;
        };
      } catch (ex) {
        $('#aiMacModalBody', m).innerHTML = `<div class="note warn">${esc(ex.message || String(ex))}</div>`;
      }
    };

    $('#aiMacSetupBtn').onclick = () => openMacSyncModal();

    $('#aiMacSyncBtn').onclick = async () => {
      const b = $('#aiMacSyncBtn');
      b.disabled = true;
      try {
        const res = await api('/api/ai/sync-macs?waitMs=2500', { body: {} });
        await load(false);
        if ((res.onlineCount || 0) === 0) {
          toast('No live Mac agents online — opening Mac Setup');
          openMacSyncModal('No live Mac agents are connected right now. Run the 1-line installer on your Mac(s) so Sync Macs can wake them anytime.');
        } else if ((res.syncedCount || 0) > 0) {
          toast(`Synced ${res.syncedCount} Mac(s) successfully`);
        } else {
          toast(`Sent sync wakeup to ${res.onlineCount} online Mac(s)`);
        }
      } catch (ex) {
        toastErr(ex);
      } finally {
        b.disabled = false;
      }
    };

    $('#aiSyncBtn').onclick = async () => {
      const b = $('#aiSyncBtn'); b.disabled = true;
      await load(true);
      b.disabled = false;
    };

    $('#aiProjSearch').oninput = e => { projQ = e.target.value.trim().toLowerCase(); renderProjects(); };
    $('#aiProjFilter').onclick = e => {
      const btn = e.target.closest('[data-pf]');
      if (!btn) return;
      projFilter = btn.dataset.pf;
      $$('#aiProjFilter button').forEach(x => x.classList.toggle('on', x === btn));
      renderProjects();
    };
    $('#aiChartMode').onclick = e => {
      const btn = e.target.closest('[data-m]');
      if (!btn) return;
      chartMode = btn.dataset.m;
      render();
    };

    $('#aiCurSeg').onclick = async e => {
      const btn = e.target.closest('[data-cur]');
      if (!btn || !rep) return;
      const next = Object.assign({}, rep.billing, { displayCurrency: btn.dataset.cur });
      try {
        const r = await api('/api/ai/billing', { body: next });
        rep.billing = r.billing;
        render();
      } catch (ex) { toastErr(ex); }
    };

    $('#aiBillingBtn').onclick = () => {
      if (!rep) return;
      const b = rep.billing || { displayCurrency: 'USD', vndPerUsd: 25400, audPerUsd: 1.55, monthlyBudget: 0, plans: [] };
      const accounts = rep.accounts || [];
      const planByID = new Map((b.plans || []).map(p => [p.id, p]));
      accounts.forEach(a => {
        if (!planByID.has(a.id)) planByID.set(a.id, { id: a.id, monthlyFee: a.monthlyFee || 0, currency: a.feeCurrency || 'USD', planName: a.planLabel || a.id });
      });
      const plans = [...planByID.values()];
      const m = openModal({
        title: 'Currency Rates & Token Cost Target',
        body: `<form class="form" id="aiBillForm">
          <div class="grid g2" style="gap:10px">
            <label class="field"><span>Display Currency</span><select name="displayCurrency">
              <option value="USD" ${b.displayCurrency === 'USD' ? 'selected' : ''}>USD ($)</option>
              <option value="VND" ${b.displayCurrency === 'VND' ? 'selected' : ''}>VND (₫)</option>
              <option value="AUD" ${b.displayCurrency === 'AUD' ? 'selected' : ''}>AUD (A$)</option>
            </select></label>
            <label class="field"><span>30-Day Token Cost Target (${esc(b.displayCurrency || 'USD')}, 0 = off)</span>
              <input name="monthlyBudget" type="number" step="any" min="0" class="mono" value="${b.monthlyBudget || 0}"></label>
            <label class="field"><span>Exchange Rate (VND / 1 USD)</span>
              <input name="vndPerUsd" type="number" step="any" min="1000" class="mono" value="${b.vndPerUsd || 25400}"></label>
            <label class="field"><span>Exchange Rate (AUD / 1 USD)</span>
              <input name="audPerUsd" type="number" step="0.01" min="0.1" class="mono" value="${b.audPerUsd || 1.55}"></label>
          </div>
          <div style="border-top:1px solid var(--line);padding-top:12px">
            <div style="font-weight:700;margin-bottom:8px">Reference Plan Metadata (optional)</div>
            ${plans.map((p, i) => `<div class="grid g3" style="gap:8px;margin-bottom:10px">
              <label class="field"><span>${esc(p.id)} Label</span><input name="pname_${i}" value="${esc(p.planName)}"></label>
              <label class="field"><span>Plan Price</span><input name="pfee_${i}" type="number" step="any" min="0" class="mono" value="${p.monthlyFee}"></label>
              <label class="field"><span>Currency</span><select name="pcur_${i}">
                <option value="USD" ${p.currency === 'USD' ? 'selected' : ''}>USD</option>
                <option value="AUD" ${p.currency === 'AUD' ? 'selected' : ''}>AUD</option>
                <option value="VND" ${p.currency === 'VND' ? 'selected' : ''}>VND</option>
              </select></label>
            </div>`).join('')}
          </div>
        </form>`,
        foot: `<button class="btn" data-close>Cancel</button><button class="btn primary" id="aiBillSave">${ico('save', 'sm')}Save Settings</button>`,
      });
      $('#aiBillSave', m).onclick = async () => {
        const f = $('#aiBillForm', m);
        const nextPlans = plans.map((p, i) => ({
          id: p.id,
          planName: f[`pname_${i}`].value.trim() || p.id,
          monthlyFee: Math.max(0, parseFloat(f[`pfee_${i}`].value) || 0),
          currency: f[`pcur_${i}`].value,
        }));
        const payload = {
          displayCurrency: f.displayCurrency.value,
          monthlyBudget: Math.max(0, parseFloat(f.monthlyBudget.value) || 0),
          vndPerUsd: Math.max(1000, parseFloat(f.vndPerUsd.value) || 25400),
          audPerUsd: Math.max(0.1, parseFloat(f.audPerUsd.value) || 1.55),
          plans: nextPlans,
        };
        try {
          await api('/api/ai/billing', { body: payload });
          toast('Saved AI cost settings');
          m.close();
          load(false);
        } catch (ex) { toastErr(ex); }
      };
    };

    const onVis = () => {
      if (!document.hidden && (!rep || Date.now() - new Date(rep.updatedAt).getTime() > 120000)) {
        load(false);
      }
    };
    document.addEventListener('visibilitychange', onVis);
    every(120000, () => load(false));
    return () => { document.removeEventListener('visibilitychange', onVis); chart.destroy(); };
  },
};
