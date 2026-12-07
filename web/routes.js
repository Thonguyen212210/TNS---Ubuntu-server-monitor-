'use strict';
/* Azure Cloud Console — Built-in Nginx-like Domain & Path Reverse Proxy Router.
   Depends on app.js & pages.js. */

pages.routes = {
  title: 'Domain Router',
  sub: 'Built-in Nginx-style reverse proxy with automatic Let\'s Encrypt HTTPS for VM1 & VM2 services',
  mount(v) {
    v.innerHTML = `
      <div class="grid g4">
        <div class="card stat"><div class="k">Active Routes</div><div class="v ok" id="rtActive">—</div></div>
        <div class="card stat"><div class="k">Routed Domains</div><div class="v acc" id="rtDomains">—</div></div>
        <div class="card stat"><div class="k">Proxied Requests</div><div class="v" id="rtHits">—</div></div>
        <div class="card stat"><div class="k">Auto HTTPS (ACME)</div><div class="v ok" id="rtTls" style="font-size:22px;margin-top:8px">—</div></div>
      </div>

      <div class="note info mt" id="rtDnsHint" style="margin-bottom:0"></div>

      <div class="grid g-main mt">
        <div class="card">
          <div class="card-h">
            <span class="card-t">${ico('route', 'sm')} Proxy Routes</span>
            <span class="card-sub" id="rtCount"></span>
            <span class="sp"></span>
            <button class="btn sm" id="rtRefresh">${ico('refresh', 'sm')}Refresh</button>
            <button class="btn sm primary" id="rtNew">${ico('plus', 'sm')}Add Route</button>
          </div>
          <div class="tbl-wrap">
            <table class="tbl">
              <thead><tr><th>Enabled</th><th>Domain &amp; Path</th><th>Upstream Target</th><th>Options</th><th class="num">Hits / Status</th><th></th></tr></thead>
              <tbody id="rtBody"><tr><td colspan="6" class="empty">Loading…</td></tr></tbody>
            </table>
          </div>
        </div>

        <div class="card" style="align-self:start">
          <div class="card-h"><span class="card-t" id="rtFormTitle">Add Domain Route</span><span class="sp"></span>
            <button class="btn sm ghost hidden" id="rtCancelEdit">Cancel edit</button></div>
          <form class="form" id="rtForm">
            <input type="hidden" name="id" value="">
            <label class="field">
              <span>Domain (FQDN)</span>
              <input name="domain" class="mono" placeholder="app.yourdomain.com" required>
            </label>
            <div class="row" style="gap:6px;margin-top:-8px" id="rtDomPresets"></div>
            <label class="field">
              <span>Path Prefix</span>
              <input name="pathPrefix" class="mono" value="/" placeholder="/ or /app">
            </label>
            <label class="field">
              <span>Upstream URL (VM1 local or VM2 private IP)</span>
              <input name="upstream" class="mono" placeholder="http://10.0.1.4:8080" required>
            </label>
            <div class="row" style="gap:6px;margin-top:-8px" id="rtUpPresets">
              <button type="button" class="btn sm" data-up="http://127.0.0.1:3000">VM1 :3000</button>
              <button type="button" class="btn sm" data-up="http://127.0.0.1:8080">VM1 :8080</button>
              <button type="button" class="btn sm" data-up="http://10.0.1.4:3000">VM2 :3000</button>
              <button type="button" class="btn sm" data-up="http://10.0.1.4:8080">VM2 :8080</button>
            </div>
            <div class="grid" style="gap:9px">
              <label class="row" style="justify-content:space-between;cursor:pointer">
                <span><b>Enable Route</b><div class="dim" style="font-size:12px">Serve live traffic &amp; auto-provision SSL</div></span>
                <label class="switch"><input type="checkbox" name="enabled" checked><i></i></label>
              </label>
              <label class="row" style="justify-content:space-between;cursor:pointer">
                <span><b>Strip Path Prefix</b><div class="dim" style="font-size:12px">Forward <span class="mono">/app/x</span> as <span class="mono">/x</span> to upstream</div></span>
                <label class="switch"><input type="checkbox" name="stripPrefix"><i></i></label>
              </label>
              <label class="row" style="justify-content:space-between;cursor:pointer">
                <span><b>Preserve Host Header</b><div class="dim" style="font-size:12px">Keep incoming domain in <span class="mono">Host</span> header</div></span>
                <label class="switch"><input type="checkbox" name="preserveHost"><i></i></label>
              </label>
              <label class="row" style="justify-content:space-between;cursor:pointer">
                <span><b>Skip Upstream TLS Verify</b><div class="dim" style="font-size:12px">Allow self-signed HTTPS on backend service</div></span>
                <label class="switch"><input type="checkbox" name="insecureTls"><i></i></label>
              </label>
            </div>
            <label class="field">
              <span>Note (optional)</span>
              <input name="note" maxlength="120" placeholder="e.g. Grafana on VM2">
            </label>
            <div class="row">
              <button class="btn primary" type="submit" id="rtSaveBtn">${ico('save', 'sm')}Save Route</button>
              <button class="btn" type="button" id="rtTestFormBtn">${ico('plug', 'sm')}Test Upstream</button>
            </div>
            <pre class="probe-out hidden" id="rtTestOut"></pre>
          </form>
        </div>
      </div>`;

    let state = { routes: [], consoleHost: '', autocert: false, publicIp: '', fqdn: '' };

    const resetForm = () => {
      const f = $('#rtForm');
      f.id.value = '';
      f.domain.value = '';
      f.pathPrefix.value = '/';
      f.upstream.value = '';
      f.enabled.checked = true;
      f.stripPrefix.checked = false;
      f.preserveHost.checked = false;
      f.insecureTls.checked = false;
      f.note.value = '';
      $('#rtFormTitle').textContent = 'Add Domain Route';
      $('#rtCancelEdit').classList.add('hidden');
      $('#rtTestOut').classList.add('hidden');
    };

    const fillForm = rt => {
      const f = $('#rtForm');
      f.id.value = rt.id;
      f.domain.value = rt.domain;
      f.pathPrefix.value = rt.pathPrefix || '/';
      f.upstream.value = rt.upstream;
      f.enabled.checked = !!rt.enabled;
      f.stripPrefix.checked = !!rt.stripPrefix;
      f.preserveHost.checked = !!rt.preserveHost;
      f.insecureTls.checked = !!rt.insecureTls;
      f.note.value = rt.note || '';
      $('#rtFormTitle').textContent = 'Edit Route · ' + rt.domain;
      $('#rtCancelEdit').classList.remove('hidden');
      $('#rtTestOut').classList.add('hidden');
      f.domain.focus();
    };

    const targetTag = up => {
      if (/10\.0\.1\./.test(up)) return '<span class="badge acc">VM2 Private</span>';
      if (/127\.0\.0\.1|localhost|10\.0\.0\.4/.test(up)) return '<span class="badge">VM1 Local</span>';
      return '<span class="badge">External</span>';
    };

    const render = () => {
      const routes = state.routes || [];
      const active = routes.filter(r => r.enabled).length;
      const doms = new Set(routes.filter(r => r.enabled).map(r => r.domain));
      const hits = routes.reduce((s, r) => s + (r.hits || 0), 0);
      $('#rtActive').textContent = `${active}/${routes.length}`;
      $('#rtDomains').textContent = String(doms.size);
      $('#rtHits').textContent = hits.toLocaleString();
      $('#rtTls').textContent = state.autocert ? 'Let\'s Encrypt' : 'Manual TLS';
      $('#rtCount').textContent = `${routes.length} routes`;

      const pub = state.publicIp || '20.205.12.112';
      const cname = state.consoleHost || state.fqdn || location.hostname;
      $('#rtDnsHint').innerHTML = `<b>Point any custom domain to this VM:</b> Create an <span class="mono">A</span> record → <b class="mono">${esc(pub)}</b> or a <span class="mono">CNAME</span> record → <b class="mono">${esc(cname)}</b>. Let's Encrypt SSL is provisioned automatically on the first HTTPS request (zero restart, WebSocket supported). You can also add subpaths like <span class="mono">${esc(cname)}/app</span>.`;

      $('#rtDomPresets').innerHTML = cname
        ? `<button type="button" class="btn sm" data-dom="${esc(cname)}" data-path="/app">Subpath on ${esc(cname)}</button>`
        : '';

      $('#rtBody').innerHTML = routes.map(rt => {
        const fullUrl = `https://${rt.domain}${rt.pathPrefix === '/' ? '' : rt.pathPrefix}`;
        const isSubpath = state.consoleHost && rt.domain === state.consoleHost;
        const opts = [
          isSubpath ? '<span class="badge">Console Subpath</span>' : '<span class="badge ok">Auto SSL</span>',
          rt.stripPrefix ? '<span class="badge">Strip</span>' : '',
          rt.preserveHost ? '<span class="badge">Host</span>' : '',
          rt.insecureTls ? '<span class="badge warn">Skip TLS</span>' : '',
        ].filter(Boolean).join(' ');
        const stCls = !rt.lastStatus ? '' : rt.lastStatus < 400 ? 'ok' : rt.lastStatus < 500 ? 'warn' : 'bad';
        return `<tr>
          <td><label class="switch" title="${rt.enabled ? 'Disable' : 'Enable'} route"><input type="checkbox" data-tog="${esc(rt.id)}" ${rt.enabled ? 'checked' : ''}><i></i></label></td>
          <td>
            <div class="row" style="gap:6px">
              <i class="dot ${rt.enabled ? 'ok' : ''}"></i>
              <a class="mono" href="${esc(fullUrl)}" target="_blank" rel="noopener"><b>${esc(rt.domain)}</b>${rt.pathPrefix !== '/' ? esc(rt.pathPrefix) : ''}</a>
            </div>
            ${rt.note ? `<div class="dim" style="font-size:12px;margin-top:2px">${esc(rt.note)}</div>` : ''}
          </td>
          <td>
            <div class="row" style="gap:6px"><span class="mono">${esc(rt.upstream)}</span>${targetTag(rt.upstream)}</div>
          </td>
          <td><div class="row" style="gap:4px">${opts}</div></td>
          <td class="num mono" style="font-size:12px">
            ${(rt.hits || 0).toLocaleString()}
            ${rt.lastStatus ? `<div><span class="badge ${stCls}">${rt.lastStatus}</span></div>` : ''}
          </td>
          <td><div class="acts">
            <button class="btn sm icon" data-test="${esc(rt.id)}" title="Test upstream connectivity">${ico('plug', 'sm')}</button>
            <button class="btn sm icon" data-edit="${esc(rt.id)}" title="Edit route">${ico('edit', 'sm')}</button>
            <button class="btn sm icon danger" data-del="${esc(rt.id)}" data-desc="${esc(rt.domain + rt.pathPrefix)}" title="Delete route">${ico('trash', 'sm')}</button>
          </div></td>
        </tr>`;
      }).join('') || `<tr><td colspan="6" class="empty">No domain routes yet — add a route on the right to proxy traffic to VM1 or VM2 services</td></tr>`;
    };

    const load = async (manual = false) => {
      try {
        state = await api('/api/routes');
        render();
        if (manual) toast('Refreshed domain routes');
      } catch (e) { toastErr(e); }
    };

    const testUpstream = async (upstream, insecureTls, outEl) => {
      if (outEl) { outEl.classList.remove('hidden'); outEl.textContent = `Testing ${upstream}…`; }
      try {
        const r = await api('/api/routes/test', { body: { upstream, insecureTls } });
        const msg = r.ok ? `OK · HTTP ${r.statusTxt} (${r.latencyMs} ms)` : `FAILED (${r.latencyMs} ms): ${r.error}`;
        if (outEl) outEl.textContent = msg;
        toast(r.ok ? `${upstream}: ${msg}` : `${upstream}: ${r.error}`, r.ok ? 'ok' : 'err');
      } catch (ex) {
        if (outEl) outEl.textContent = 'Error: ' + ex.message;
        toastErr(ex);
      }
    };

    every(15000, () => load(false));
    $('#rtRefresh').onclick = () => load(true);
    $('#rtNew').onclick = () => { resetForm(); $('#rtForm').domain.focus(); };
    $('#rtCancelEdit').onclick = resetForm;

    $('#rtDomPresets').onclick = e => {
      const b = e.target.closest('[data-dom]'); if (!b) return;
      const f = $('#rtForm');
      f.domain.value = b.dataset.dom;
      f.pathPrefix.value = b.dataset.path || '/app';
      f.stripPrefix.checked = true;
    };
    $('#rtUpPresets').onclick = e => {
      const b = e.target.closest('[data-up]'); if (!b) return;
      $('#rtForm').upstream.value = b.dataset.up;
    };
    $('#rtTestFormBtn').onclick = () => {
      const f = $('#rtForm');
      const up = f.upstream.value.trim();
      if (!up) return toast('Enter an upstream URL first', 'err');
      testUpstream(up, f.insecureTls.checked, $('#rtTestOut'));
    };

    $('#rtForm').onsubmit = async e => {
      e.preventDefault();
      const f = e.target;
      const btn = $('#rtSaveBtn'); btn.disabled = true;
      try {
        await api('/api/routes', {
          body: {
            id: f.id.value,
            domain: f.domain.value.trim(),
            pathPrefix: f.pathPrefix.value.trim() || '/',
            upstream: f.upstream.value.trim(),
            enabled: f.enabled.checked,
            stripPrefix: f.stripPrefix.checked,
            preserveHost: f.preserveHost.checked,
            insecureTls: f.insecureTls.checked,
            note: f.note.value.trim(),
          },
        });
        toast(f.id.value ? 'Route updated (live)' : 'Route added (live)');
        resetForm();
        load();
      } catch (ex) { toastErr(ex); }
      btn.disabled = false;
    };

    $('#rtBody').onchange = async e => {
      const cb = e.target.closest('[data-tog]'); if (!cb) return;
      try {
        await api('/api/routes/toggle', { body: { id: cb.dataset.tog, enabled: cb.checked } });
        toast(cb.checked ? 'Route enabled' : 'Route disabled');
        load();
      } catch (ex) { cb.checked = !cb.checked; toastErr(ex); }
    };

    $('#rtBody').onclick = async e => {
      const test = e.target.closest('[data-test]');
      if (test) {
        const rt = (state.routes || []).find(x => x.id === test.dataset.test);
        if (rt) testUpstream(rt.upstream, rt.insecureTls, null);
        return;
      }
      const ed = e.target.closest('[data-edit]');
      if (ed) {
        const rt = (state.routes || []).find(x => x.id === ed.dataset.edit);
        if (rt) fillForm(rt);
        return;
      }
      const del = e.target.closest('[data-del]');
      if (del) {
        if (!await confirmBox(`Delete domain route <b class="mono">${esc(del.dataset.desc)}</b>?`, { ok: 'Delete', danger: true })) return;
        try { await api('/api/routes/delete', { body: { id: del.dataset.del } }); toast('Route deleted'); load(); } catch (ex) { toastErr(ex); }
      }
    };
  },
};
