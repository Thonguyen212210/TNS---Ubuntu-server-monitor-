'use strict';
/* Lightweight On-Demand Headless Chromium Cloud Browser & Direct URL Downloader.
   Depends on app.js. */

pages.browser = {
  title: 'Web Browser',
  sub: 'On-demand sandboxed Chromium viewer & direct URL downloader (0 MB RAM when stopped; auto-sleeps after 15m idle)',
  mount(v) {
    v.innerHTML = `
      <div class="row" style="margin-bottom:12px;justify-content:space-between;gap:10px;flex-wrap:wrap">
        <div class="row" style="gap:8px;flex-wrap:wrap">
          <span class="badge" id="brStatPill">● Checking…</span>
          <span class="dim mono" id="brMetaLbl" style="font-size:12px">—</span>
        </div>
        <div class="row" style="gap:8px;flex-wrap:wrap">
          <button type="button" class="btn sm" id="brDlToggleBtn">${ico('down', 'sm')}Downloads <span class="badge" id="brDlCnt" style="margin-left:4px">0</span></button>
          <button type="button" class="btn sm" id="brStopBtn" style="display:none">${ico('stop', 'sm')}Stop (Free RAM)</button>
          <button type="button" class="btn sm primary" id="brStartBtn">${ico('play', 'sm')}Start Browser</button>
        </div>
      </div>

      <div class="card" style="padding:10px 14px;margin-bottom:12px">
        <form id="brDirectForm" class="row" style="gap:8px;flex-wrap:wrap">
          <span class="badge acc" style="flex:none">Direct Fetch (0 MB Browser)</span>
          <input type="text" id="brDirectUrl" class="mono" style="flex:1;min-width:220px;font-size:12.5px" placeholder="https://example.com/archive.tar.gz — stream directly to VPS downloads">
          <button type="submit" class="btn sm primary" id="brDirectBtn">${ico('down', 'sm')}Download to VPS</button>
        </form>
      </div>

      <div class="card" style="overflow:hidden">
        <div class="row" id="brTabBar" style="padding:8px 12px;background:var(--panel-2);border-bottom:1px solid var(--line);gap:6px;overflow-x:auto">
          <div id="brTabs" class="row" style="gap:6px;flex:1;min-width:0;flex-wrap:nowrap;overflow-x:auto"></div>
          <button type="button" class="btn sm ghost" id="brNewTabBtn" title="New Tab">${ico('plus', 'sm')}Tab</button>
        </div>
        <form id="brUrlForm" class="row" style="padding:8px 12px;border-bottom:1px solid var(--line);gap:6px;flex-wrap:wrap">
          <button type="button" class="btn sm ghost" id="brBackBtn" title="Back">←</button>
          <button type="button" class="btn sm ghost" id="brFwdBtn" title="Forward">→</button>
          <button type="button" class="btn sm ghost" id="brReloadBtn" title="Reload">${ico('refresh', 'sm')}</button>
          <input type="text" id="brUrlInput" class="mono" style="flex:1;min-width:200px;font-size:13px" placeholder="Enter URL (https://...) and press Enter to browse…">
          <button type="submit" class="btn sm primary">Go</button>
          <button type="button" class="btn sm" id="brPasteBtn" title="Send clipboard text into active page input">Paste</button>
        </form>
        <div id="brStage" style="position:relative;width:100%;height:68vh;min-height:460px;max-height:820px;background:#0b101b;display:flex;align-items:center;justify-content:center;overflow:hidden">
          <canvas id="brCanvas" tabindex="0" style="width:100%;height:100%;display:block;outline:none;cursor:default"></canvas>
          <div id="brOverlay" style="position:absolute;inset:0;display:flex;flex-direction:column;align-items:center;justify-content:center;gap:12px;background:rgba(11,16,27,.86);color:#e2e8f0;padding:24px;text-align:center">
            <div style="font-size:17px;font-weight:700" id="brOvTitle">Cloud Browser is Sleeping (0 MB RAM)</div>
            <div class="dim" style="max-width:460px;font-size:13px;line-height:1.5" id="brOvSub">Click <b>Start Browser</b> or enter any URL above and press Enter. Headless Chromium runs isolated under the non-root <span class="mono">browser</span> user and auto-sleeps after 15 minutes idle.</div>
            <button type="button" class="btn primary" id="brOvStartBtn">${ico('play', 'sm')}Start Browser</button>
          </div>
        </div>
      </div>

      <div class="card mt" id="brDlCard">
        <div class="card-h">
          <span class="card-t">${ico('down', 'sm')} Downloaded Files on Server</span>
          <span class="card-sub mono" id="brDlDirLbl">—</span>
          <span class="sp"></span>
          <button type="button" class="btn sm ghost" id="brDlRefreshBtn">${ico('refresh', 'sm')}Refresh</button>
        </div>
        <div id="brDlActiveWrap" style="padding:0 16px"></div>
        <div class="tbl-wrap">
          <table class="tbl">
            <thead>
              <tr>
                <th>Filename</th>
                <th class="num">Size</th>
                <th>Modified</th>
                <th class="num">Actions</th>
              </tr>
            </thead>
            <tbody id="brDlBody"><tr><td colspan="4" class="empty">No downloaded files yet.</td></tr></tbody>
          </table>
        </div>
      </div>
    `;

    const fmtSz = n => {
      if (!n || n < 0) return '0 B';
      const u = ['B', 'KB', 'MB', 'GB', 'TB'];
      let i = 0;
      let val = n;
      while (val >= 1024 && i < u.length - 1) { val /= 1024; i++; }
      return (val >= 10 || i === 0 ? val.toFixed(0) : val.toFixed(1)) + ' ' + u[i];
    };

    const canvas = $('#brCanvas');
    const ctx = canvas.getContext('2d');
    let state = null;
    let ws = null;
    let closed = false;
    let viewW = 1280, viewH = 760;
    let urlEditing = false;
    let lastMoveSent = 0;
    let dlOpen = true;

    const sendWS = obj => {
      if (ws && ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify(obj));
        return true;
      }
      return false;
    };

    const renderDownloads = dl => {
      const data = dl || (state && state.downloads) || { active: [], files: [] };
      const active = data.active || [];
      const files = data.files || [];
      const dlCnt = $('#brDlCnt');
      if (dlCnt) {
        dlCnt.textContent = String(active.filter(a => a.state === 'inProgress').length || files.length);
        dlCnt.className = 'badge ' + (active.some(a => a.state === 'inProgress') ? 'warn' : (files.length ? 'ok' : ''));
      }
      $('#brDlActiveWrap').innerHTML = active.map(d => {
        const pct = d.totalBytes > 0 ? Math.min(100, Math.round((d.receivedBytes / d.totalBytes) * 100)) : 0;
        const stCls = d.state === 'canceled' ? 'bad' : 'warn';
        return `<div style="padding:10px 0;border-bottom:1px solid var(--line)">
          <div class="row" style="justify-content:space-between;margin-bottom:5px;font-size:12.5px">
            <span><span class="badge ${stCls}">${esc(d.source || 'dl')}</span> <b>${esc(d.filename)}</b> ${d.error ? `<span class="bad">— ${esc(d.error)}</span>` : ''}</span>
            <span class="mono dim">${fmtSz(d.receivedBytes)}${d.totalBytes > 0 ? ' / ' + fmtSz(d.totalBytes) + ` (${pct}%)` : ''}</span>
          </div>
          ${d.state === 'inProgress' ? `<div class="meter"><i class="ok" style="width:${d.totalBytes > 0 ? pct : 35}%"></i></div>` : ''}
        </div>`;
      }).join('');

      $('#brDlBody').innerHTML = files.map(f => `<tr>
        <td class="mono"><b>${esc(f.name)}</b></td>
        <td class="num mono">${fmtSz(f.size)}</td>
        <td class="dim" style="white-space:nowrap">${f.modTime ? fmtAgo(f.modTime) : '—'}</td>
        <td class="num" style="white-space:nowrap">
          <a class="btn sm primary" href="/api/browser/download?file=${encodeURIComponent(f.name)}" download="${esc(f.name)}">${ico('down', 'sm')}Save to Mac</a>
          <button type="button" class="btn sm ghost" data-br-del="${esc(f.name)}" title="Delete from server">${ico('trash', 'sm')}</button>
        </td>
      </tr>`).join('') || `<tr><td colspan="4" class="empty">No downloaded files in server downloads folder.</td></tr>`;
    };

    const renderState = st => {
      state = st;
      if (!st) return;
      const pill = $('#brStatPill');
      const meta = $('#brMetaLbl');
      const ov = $('#brOverlay');
      if (!st.installed) {
        pill.className = 'badge bad';
        pill.textContent = '● Chromium Not Installed';
        meta.textContent = 'Install google-chrome-stable on server (Direct Fetch still works)';
        $('#brOvTitle').textContent = 'Chromium binary not found on server';
        $('#brOvSub').textContent = 'Direct Fetch above works immediately with 0 dependencies. Install Google Chrome / Chromium on VPS to enable interactive Cloud Browser.';
        $('#brOvStartBtn').style.display = 'none';
        ov.style.display = 'flex';
      } else if (st.running) {
        pill.className = 'badge ok';
        pill.textContent = '● Running';
        const remMin = st.idleLeftSeconds ? Math.ceil(st.idleLeftSeconds / 60) + 'm idle sleep' : 'active';
        meta.textContent = `${st.sandboxUser ? 'user:' + st.sandboxUser + ' · ' : ''}${remMin}`;
        ov.style.display = 'none';
      } else {
        pill.className = 'badge';
        pill.textContent = '● Sleeping (0 MB)';
        meta.textContent = st.lastError ? 'Error: ' + st.lastError : `Auto-sleeps after ${st.idleMinutes || 15}m idle`;
        $('#brOvTitle').textContent = 'Cloud Browser is Sleeping (0 MB RAM)';
        $('#brOvSub').innerHTML = 'Click <b>Start Browser</b> or enter any URL above and press Enter. Runs isolated on the VPS and auto-sleeps after 15 minutes idle.';
        $('#brOvStartBtn').style.display = '';
        ov.style.display = 'flex';
      }
      $('#brStartBtn').style.display = st.installed && !st.running ? '' : 'none';
      $('#brStopBtn').style.display = st.running ? '' : 'none';
      $('#brDlDirLbl').textContent = st.downloadsDir || '—';

      const tabs = st.tabs || [];
      $('#brTabs').innerHTML = tabs.map(t => `<div class="btn sm ${t.active ? 'primary' : 'ghost'}" data-tab="${esc(t.targetId)}" style="max-width:210px;gap:6px;flex:none">
        <span class="trunc" title="${esc(t.url)}">${esc(t.title || t.url || 'New Tab')}</span>
        ${tabs.length > 1 ? `<span data-tab-close="${esc(t.targetId)}" style="opacity:.75;padding:0 2px" title="Close tab">×</span>` : ''}
      </div>`).join('') || `<span class="dim" style="font-size:12px">No active tabs</span>`;

      if (!urlEditing && st.activeUrl !== undefined) {
        $('#brUrlInput').value = st.activeUrl === 'about:blank' ? '' : (st.activeUrl || '');
      }
      renderDownloads(st.downloads);
    };

    const syncSize = () => {
      const stg = $('#brStage');
      if (!stg) return;
      const rect = stg.getBoundingClientRect();
      const w = Math.max(480, Math.min(1920, Math.round(rect.width)));
      const h = Math.max(360, Math.min(1200, Math.round(rect.height)));
      if (w !== canvas.width || h !== canvas.height) {
        canvas.width = w;
        canvas.height = h;
      }
      viewW = w;
      viewH = h;
      sendWS({ action: 'resize', width: w, height: h, dpr: 1 });
    };

    const connectWS = () => {
      if (closed) return;
      const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
      ws = new WebSocket(`${proto}//${location.host}/ws/browser`);
      ws.binaryType = 'arraybuffer';
      ws.onopen = () => syncSize();
      ws.onmessage = ev => {
        if (ev.data instanceof ArrayBuffer) {
          const view = new Uint8Array(ev.data);
          if (view.length < 2 || view[0] !== 1) return;
          const blob = new Blob([view.subarray(1)], { type: 'image/jpeg' });
          createImageBitmap(blob).then(bmp => {
            if (canvas.width !== bmp.width || canvas.height !== bmp.height) {
              canvas.width = bmp.width;
              canvas.height = bmp.height;
            }
            ctx.drawImage(bmp, 0, 0, canvas.width, canvas.height);
            bmp.close();
          }).catch(() => {});
          return;
        }
        try {
          const msg = JSON.parse(ev.data);
          if (msg.type === 'state') renderState(msg.state);
          else if (msg.type === 'downloads') renderDownloads(msg.downloads);
          else if (msg.type === 'error' && msg.error) toastErr(msg.error);
        } catch (_) {}
      };
      ws.onclose = () => {
        if (!closed) setTimeout(connectWS, 2000);
      };
    };

    const canvasCoords = e => {
      const r = canvas.getBoundingClientRect();
      const sx = canvas.width / Math.max(1, r.width);
      const sy = canvas.height / Math.max(1, r.height);
      return {
        x: Math.round((e.clientX - r.left) * sx),
        y: Math.round((e.clientY - r.top) * sy),
      };
    };

    const modMask = e => (e.altKey ? 1 : 0) | (e.ctrlKey ? 2 : 0) | (e.metaKey ? 4 : 0) | (e.shiftKey ? 8 : 0);
    const btnName = b => (b === 2 ? 'right' : b === 1 ? 'middle' : 'left');

    canvas.addEventListener('contextmenu', e => e.preventDefault());
    canvas.addEventListener('mousedown', e => {
      canvas.focus();
      const { x, y } = canvasCoords(e);
      sendWS({ action: 'mouse', type: 'mousePressed', x, y, button: btnName(e.button), clickCount: e.detail || 1, modifiers: modMask(e) });
    });
    canvas.addEventListener('mouseup', e => {
      const { x, y } = canvasCoords(e);
      sendWS({ action: 'mouse', type: 'mouseReleased', x, y, button: btnName(e.button), clickCount: e.detail || 1, modifiers: modMask(e) });
    });
    canvas.addEventListener('mousemove', e => {
      const now = performance.now();
      if (now - lastMoveSent < 28) return;
      lastMoveSent = now;
      const { x, y } = canvasCoords(e);
      sendWS({ action: 'mouse', type: 'mouseMoved', x, y, button: 'none', modifiers: modMask(e) });
    });
    canvas.addEventListener('wheel', e => {
      e.preventDefault();
      const { x, y } = canvasCoords(e);
      sendWS({ action: 'wheel', x, y, deltaX: e.deltaX, deltaY: e.deltaY, modifiers: modMask(e) });
    }, { passive: false });

    canvas.addEventListener('keydown', async e => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'v') {
        e.preventDefault();
        try {
          const txt = await navigator.clipboard.readText();
          if (txt) sendWS({ action: 'paste', text: txt });
        } catch (_) {}
        return;
      }
      e.preventDefault();
      const printable = e.key.length === 1 && !e.ctrlKey && !e.metaKey;
      sendWS({
        action: 'key',
        type: printable ? 'keyDown' : 'rawKeyDown',
        key: e.key,
        code: e.code,
        text: printable ? e.key : (e.key === 'Enter' ? '\r' : ''),
        windowsVirtualKeyCode: e.keyCode || 0,
        modifiers: modMask(e),
      });
    });
    canvas.addEventListener('keyup', e => {
      e.preventDefault();
      sendWS({
        action: 'key',
        type: 'keyUp',
        key: e.key,
        code: e.code,
        windowsVirtualKeyCode: e.keyCode || 0,
        modifiers: modMask(e),
      });
    });

    const startBrowser = async () => {
      $('#brStartBtn').disabled = true;
      $('#brOvStartBtn').disabled = true;
      try {
        const st = await api('/api/browser/start', { body: {} });
        renderState(st);
        syncSize();
        sendWS({ action: 'start' });
      } catch (ex) { toastErr(ex); }
      $('#brStartBtn').disabled = false;
      $('#brOvStartBtn').disabled = false;
    };

    $('#brStartBtn').onclick = startBrowser;
    $('#brOvStartBtn').onclick = startBrowser;
    $('#brStopBtn').onclick = async () => {
      try { renderState(await api('/api/browser/stop', { body: {} })); } catch (ex) { toastErr(ex); }
    };

    $('#brUrlInput').onfocus = () => { urlEditing = true; };
    $('#brUrlInput').onblur = () => { urlEditing = false; };
    $('#brUrlForm').onsubmit = e => {
      e.preventDefault();
      const raw = $('#brUrlInput').value.trim();
      if (!raw) return;
      urlEditing = false;
      $('#brUrlInput').blur();
      canvas.focus();
      sendWS({ action: 'navigate', url: raw });
    };
    $('#brBackBtn').onclick = () => sendWS({ action: 'back' });
    $('#brFwdBtn').onclick = () => sendWS({ action: 'forward' });
    $('#brReloadBtn').onclick = () => sendWS({ action: 'reload' });
    $('#brNewTabBtn').onclick = () => sendWS({ action: 'newTab', url: 'about:blank' });

    $('#brTabs').onclick = e => {
      const clsBtn = e.target.closest('[data-tab-close]');
      if (clsBtn) {
        e.stopPropagation();
        sendWS({ action: 'closeTab', targetId: clsBtn.dataset.tabClose });
        return;
      }
      const tabBtn = e.target.closest('[data-tab]');
      if (tabBtn) sendWS({ action: 'switchTab', targetId: tabBtn.dataset.tab });
    };

    $('#brPasteBtn').onclick = async () => {
      try {
        const txt = await navigator.clipboard.readText();
        if (txt) { sendWS({ action: 'paste', text: txt }); toast('Sent clipboard text'); }
      } catch (_) {
        const txt = prompt('Paste text to type into browser:');
        if (txt) sendWS({ action: 'paste', text: txt });
      }
    };

    $('#brDirectForm').onsubmit = async e => {
      e.preventDefault();
      const raw = $('#brDirectUrl').value.trim();
      if (!raw) return;
      const btn = $('#brDirectBtn');
      btn.disabled = true;
      try {
        await api('/api/browser/fetch-url', { body: { url: raw } });
        toast('Started direct download to server');
        $('#brDirectUrl').value = '';
      } catch (ex) { toastErr(ex); }
      btn.disabled = false;
    };

    $('#brDlToggleBtn').onclick = () => {
      dlOpen = !dlOpen;
      $('#brDlCard').style.display = dlOpen ? '' : 'none';
    };
    $('#brDlRefreshBtn').onclick = async () => {
      try { renderState(await api('/api/browser/state')); } catch (ex) { toastErr(ex); }
    };
    $('#brDlBody').onclick = async e => {
      const del = e.target.closest('[data-br-del]');
      if (!del) return;
      const name = del.dataset.brDel;
      if (!await confirmBox(`Delete <b>${esc(name)}</b> from server downloads?`, { ok: 'Delete', danger: true })) return;
      try {
        const r = await api('/api/browser/downloads/delete', { body: { name } });
        renderDownloads(r.downloads);
        toast('Deleted ' + name);
      } catch (ex) { toastErr(ex); }
    };

    const onResize = () => syncSize();
    window.addEventListener('resize', onResize);

    api('/api/browser/state').then(renderState).catch(() => {});
    connectWS();
    every(20000, async () => {
      try { renderState(await api('/api/browser/state')); } catch (_) {}
    }, false);

    return () => {
      closed = true;
      window.removeEventListener('resize', onResize);
      if (ws) try { ws.close(); } catch (_) {}
    };
  },
};
