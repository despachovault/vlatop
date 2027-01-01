(() => {
  const ico = (name, size = 16, cls = '') => window.VL_ICON(name, size, cls);
  const catIco = (cat) => window.VL_CAT_ICON(cat);

  const state = {
    user: null,
    debian: 'trixie',
    mode: 'incus',
    zIndex: 20,
    windows: new Map(), // id -> { el, title, icon, minimized, maximized, cleanup, onResize }
    activeWindow: null,
    statusTimer: null,
    heartbeatTimer: null,
    lastSystemData: null,
  };

  const $ = (sel, root = document) => root.querySelector(sel);
  const el = (tag, cls, html) => {
    const node = document.createElement(tag);
    if (cls) node.className = cls;
    if (html !== undefined) node.innerHTML = html;
    return node;
  };

  function escapeHtml(s) {
    return String(s).replace(/[&<>"']/g, (c) => ({
      '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
    }[c]));
  }

  function toast(msg, iconName = 'check') {
    const c = $('#toast-container');
    const t = el('div', 'toast', `${ico(iconName, 14)}<span>${escapeHtml(msg)}</span><div class="toast-bar"></div>`);
    c.appendChild(t);
    setTimeout(() => t.remove(), 3300);
  }

  async function api(url, opts = {}) {
    const headers = opts.headers || {};
    if (opts.body && !(opts.body instanceof FormData) && !headers['Content-Type']) {
      headers['Content-Type'] = 'application/json';
    }
    const res = await fetch(url, { ...opts, headers });
    const isJson = (res.headers.get('Content-Type') || '').includes('application/json');
    const data = isJson ? await res.json() : await res.text();
    if (!res.ok) throw new Error((data && data.error) || `HTTP ${res.status}`);
    return data;
  }

  // Hydrate static SVG icon slots
  function hydrateIcons(root = document) {
    root.querySelectorAll('[data-icon]').forEach((node) => {
      const name = node.getAttribute('data-icon');
      const size = node.closest('.icon-badge.sm') ? 17 : (node.closest('.icon-badge') ? 22 : 15);
      node.innerHTML = ico(name, size);
    });
  }
  hydrateIcons();

  // --- Theme & Wallpaper Persistence ---
  function applyTheme(theme) {
    const next = theme === 'light' ? 'light' : 'dark';
    document.documentElement.setAttribute('data-theme', next);
    localStorage.setItem('vlatop_theme', next);
    const btn = $('#btn-theme-toggle');
    if (btn) btn.innerHTML = ico(next === 'light' ? 'moon' : 'sun', 16);
  }
  function applyWallpaper(wall) {
    const allowed = ['aurora', 'ocean', 'forest', 'graphite', 'crystal'];
    const next = allowed.includes(wall) ? wall : 'aurora';
    document.documentElement.setAttribute('data-wall', next);
    localStorage.setItem('vlatop_wall', next);
    document.querySelectorAll('.swatch').forEach((s) => s.classList.toggle('active', s.dataset.wall === next));
    if (next === 'crystal') applyTheme('light');
    else if (localStorage.getItem('vlatop_theme') === 'light' && wall !== 'crystal') applyTheme('dark');
  }

  applyTheme(localStorage.getItem('vlatop_theme') || 'dark');
  const savedWall = localStorage.getItem('vlatop_wall') || 'aurora';
  document.documentElement.setAttribute('data-wall', savedWall);
  document.querySelectorAll('.swatch').forEach((s) => {
    s.classList.toggle('active', s.dataset.wall === savedWall);
    s.addEventListener('click', () => applyWallpaper(s.dataset.wall));
  });
  $('#btn-theme-toggle').addEventListener('click', () => {
    applyTheme(document.documentElement.getAttribute('data-theme') === 'light' ? 'dark' : 'light');
  });
  $('#qp-theme').addEventListener('click', () => {
    applyTheme(document.documentElement.getAttribute('data-theme') === 'light' ? 'dark' : 'light');
  });

  // --- Clock ---
  function updateClock() {
    $('#clock').textContent = new Date().toLocaleTimeString('es-ES', { hour: '2-digit', minute: '2-digit' });
  }
  setInterval(updateClock, 10000);
  updateClock();

  // --- Context Menu ---
  const ctxMenu = $('#ctx-menu');
  function hidePopups() {
    $('#start-menu').classList.add('hidden');
    $('#quick-panel').classList.add('hidden');
    ctxMenu.classList.add('hidden');
  }
  function showContextMenu(x, y, items) {
    ctxMenu.innerHTML = '';
    for (const it of items) {
      if (it === 'sep') {
        ctxMenu.appendChild(el('div', 'ctx-sep'));
        continue;
      }
      const b = el('button', 'ctx-item' + (it.danger ? ' danger' : ''), `${ico(it.icon || 'box', 14)}<span>${escapeHtml(it.label)}</span>`);
      b.addEventListener('click', (e) => {
        e.stopPropagation();
        hidePopups();
        it.action();
      });
      ctxMenu.appendChild(b);
    }
    ctxMenu.classList.remove('hidden');
    const mw = ctxMenu.offsetWidth || 200;
    const mh = ctxMenu.offsetHeight || 180;
    ctxMenu.style.left = `${Math.min(x, window.innerWidth - mw - 8)}px`;
    ctxMenu.style.top = `${Math.min(y, window.innerHeight - mh - 62)}px`;
  }

  document.addEventListener('click', (e) => {
    if (!e.target.closest('#start-menu, #btn-start, #quick-panel, #status-pill, #ctx-menu')) {
      hidePopups();
    }
  });
  $('#desktop').addEventListener('contextmenu', (e) => {
    if (e.target.closest('.window, .taskbar, .start-menu, .quick-panel, .ctx-menu')) return;
    e.preventDefault();
    const walls = ['aurora', 'ocean', 'forest', 'graphite', 'crystal'];
    const cur = document.documentElement.getAttribute('data-wall') || 'aurora';
    const nextWall = walls[(walls.indexOf(cur) + 1) % walls.length];
    showContextMenu(e.clientX, e.clientY, [
      { icon: 'terminal', label: 'Abrir Terminal', action: () => openApp('terminal') },
      { icon: 'folder', label: 'Abrir Archivos', action: () => openApp('files') },
      { icon: 'notes', label: 'Nueva nota', action: () => openApp('notes') },
      { icon: 'store', label: 'Abrir App Store', action: () => openApp('store') },
      'sep',
      { icon: 'palette', label: `Siguiente fondo (${nextWall})`, action: () => applyWallpaper(nextWall) },
      { icon: document.documentElement.getAttribute('data-theme') === 'light' ? 'moon' : 'sun', label: 'Cambiar tema claro/oscuro', action: () => applyTheme(document.documentElement.getAttribute('data-theme') === 'light' ? 'dark' : 'light') },
      { icon: 'refresh', label: 'Actualizar estado', action: () => { refreshStatus(); toast('Estado actualizado'); } },
    ]);
  });

  // Keyboard shortcuts
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') hidePopups();
    if (e.ctrlKey && e.altKey && e.key.toLowerCase() === 't' && state.user) {
      e.preventDefault();
      openApp('terminal');
    }
  });

  // --- Auth & Boot ---
  async function boot() {
    try {
      const me = await api('/api/auth/me');
      if (me.authenticated) enterDesktop(me.user, me.debian, me.mode);
      else showLogin();
    } catch {
      showLogin();
    }
  }

  function showLogin() {
    $('#login-screen').classList.remove('hidden');
    $('#desktop').classList.add('hidden');
    hidePopups();
    clearInterval(state.statusTimer);
    clearInterval(state.heartbeatTimer);
    for (const [, w] of state.windows) {
      if (w.cleanup) w.cleanup();
      w.el.remove();
    }
    state.windows.clear();
    renderTaskbar();
  }

  function enterDesktop(user, debian, mode) {
    state.user = user;
    state.debian = debian || 'trixie';
    state.mode = mode || 'incus';
    $('#login-screen').classList.add('hidden');
    $('#desktop').classList.remove('hidden');
    $('#start-username').textContent = user.username;
    $('#start-avatar').textContent = (user.username[0] || 'U').toUpperCase();
    $('#start-meta').textContent = `Debian ${state.debian} · ${state.mode}`;
    refreshStatus();
    clearInterval(state.statusTimer);
    clearInterval(state.heartbeatTimer);
    state.statusTimer = setInterval(refreshStatus, 10000);
    state.heartbeatTimer = setInterval(() => api('/api/system/heartbeat', { method: 'POST' }).catch(() => {}), 60000);
    if (state.windows.size === 0) {
      openApp('files');
      openApp('terminal');
    }
  }

  async function refreshStatus() {
    try {
      const data = await api('/api/system/status');
      state.lastSystemData = data;
      const st = data.status;
      const dot = $('.status-dot');
      const txt = $('#status-text');
      if (st.running) {
        dot.classList.remove('stopped');
        txt.textContent = `RAM ${st.memory_used_mb}/${st.memory_limit_mb} MB · ${st.cpus} vCPU`;
      } else {
        dot.classList.add('stopped');
        txt.textContent = 'Detenido';
      }
      $('#start-meta').textContent = `Debian ${data.debian} · Btrfs ${st.disk_limit_gb} GB`;
      const ramPct = st.memory_limit_mb ? Math.min(100, Math.round((st.memory_used_mb / st.memory_limit_mb) * 100)) : 0;
      const diskPct = st.disk_limit_gb ? Math.min(100, Math.round((st.disk_used_mb / (st.disk_limit_gb * 1024)) * 100)) : 0;
      $('#qp-ram').textContent = `${st.memory_used_mb} / ${st.memory_limit_mb} MB`;
      $('#qp-ram-bar').style.width = `${ramPct}%`;
      $('#qp-disk').textContent = `${st.disk_used_mb} MB / ${st.disk_limit_gb} GB`;
      $('#qp-disk-bar').style.width = `${diskPct}%`;
      $('#qp-info').textContent = `Debian ${data.debian} · Auto-apagado tras ${data.idle_minutes} min · ${st.mode}`;
    } catch { /* ignore transient */ }
  }

  $('#login-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    const errBox = $('#login-error');
    errBox.classList.add('hidden');
    try {
      const data = await api('/api/auth/login', {
        method: 'POST',
        body: JSON.stringify({
          username: $('#login-username').value.trim(),
          password: $('#login-password').value,
        }),
      });
      $('#login-password').value = '';
      enterDesktop(data.user, data.debian, state.mode);
      toast(`Bienvenido, ${data.user.username}`);
    } catch (err) {
      errBox.textContent = err.message;
      errBox.classList.remove('hidden');
    }
  });

  // Start menu & quick panel toggles
  $('#btn-start').addEventListener('click', (e) => {
    e.stopPropagation();
    $('#quick-panel').classList.add('hidden');
    ctxMenu.classList.add('hidden');
    $('#start-menu').classList.toggle('hidden');
  });
  $('#status-pill').addEventListener('click', (e) => {
    e.stopPropagation();
    $('#start-menu').classList.add('hidden');
    ctxMenu.classList.add('hidden');
    $('#quick-panel').classList.toggle('hidden');
    refreshStatus();
  });
  $('#qp-open-sys').addEventListener('click', () => { hidePopups(); openApp('system'); });

  document.querySelectorAll('[data-open]').forEach((btn) => {
    btn.addEventListener('click', () => {
      openApp(btn.getAttribute('data-open'));
      hidePopups();
    });
  });

  $('#btn-logout').addEventListener('click', async () => {
    await api('/api/auth/logout', { method: 'POST' }).catch(() => {});
    showLogin();
  });
  $('#btn-shutdown').addEventListener('click', async () => {
    if (!confirm('¿Apagar tu contenedor vlatop de forma ordenada?')) return;
    try {
      toast('Apagando contenedor...', 'power');
      await api('/api/system/shutdown', { method: 'POST' });
      showLogin();
      toast('vlatop apagado correctamente.');
    } catch (err) {
      toast('Error: ' + err.message, 'close');
    }
  });

  // --- Window Manager (with animations & edge snap) ---
  function focusWindow(id) {
    const win = state.windows.get(id);
    if (!win) return;
    state.zIndex += 1;
    win.el.style.zIndex = state.zIndex;
    win.minimized = false;
    win.el.classList.remove('hidden');
    for (const [k, w] of state.windows) w.el.classList.toggle('focused', k === id);
    state.activeWindow = id;
    renderTaskbar();
    if (win.onResize) setTimeout(win.onResize, 30);
  }

  function renderTaskbar() {
    const bar = $('#taskbar-windows');
    bar.innerHTML = '';
    for (const [id, w] of state.windows) {
      const btn = el('button', 'task-pill' + (id === state.activeWindow && !w.minimized ? ' active' : ''), `${ico(w.icon || 'box', 14)}<span>${escapeHtml(w.shortTitle || w.title)}</span>`);
      btn.addEventListener('click', () => {
        if (state.activeWindow === id && !w.minimized) {
          w.minimized = true;
          w.el.classList.add('hidden');
          state.activeWindow = null;
          renderTaskbar();
        } else {
          focusWindow(id);
        }
      });
      bar.appendChild(btn);
    }
  }

  const snapGuide = $('#snap-preview');
  function createWindow({ id, title, shortTitle, icon = 'box', width = 680, height = 440, left, top, body, onClose, onResize }) {
    if (state.windows.has(id)) {
      focusWindow(id);
      return state.windows.get(id);
    }
    const winEl = el('div', 'window');
    const offset = (state.windows.size * 26) % 110;
    winEl.style.width = `${Math.min(width, window.innerWidth - 28)}px`;
    winEl.style.height = `${Math.min(height, window.innerHeight - 86)}px`;
    winEl.style.left = `${left ?? (120 + offset)}px`;
    winEl.style.top = `${top ?? (32 + offset)}px`;

    const titlebar = el('div', 'win-titlebar');
    const titleSpan = el('div', 'win-title', `${ico(icon, 15)}<span>${escapeHtml(title)}</span>`);
    const ctrls = el('div', 'win-controls');
    const btnMin = el('button', 'win-btn', ico('minus', 14));
    const btnMax = el('button', 'win-btn', ico('square', 12));
    const btnClose = el('button', 'win-btn close', ico('close', 14));
    ctrls.append(btnMin, btnMax, btnClose);
    titlebar.append(titleSpan, ctrls);

    const bodyWrap = el('div', 'win-body');
    bodyWrap.appendChild(body);
    const resizer = el('div', 'win-resize');
    winEl.append(titlebar, bodyWrap, resizer);
    $('#windows-layer').appendChild(winEl);

    const record = { el: winEl, title, shortTitle: shortTitle || title, icon, minimized: false, maximized: false, cleanup: onClose, onResize };
    state.windows.set(id, record);

    const toggleMax = () => {
      record.maximized = !record.maximized;
      winEl.classList.toggle('maximized', record.maximized);
      if (record.onResize) setTimeout(record.onResize, 60);
    };

    winEl.addEventListener('mousedown', () => focusWindow(id));
    titlebar.addEventListener('dblclick', (e) => { if (!e.target.closest('.win-controls')) toggleMax(); });
    btnMin.addEventListener('click', (e) => {
      e.stopPropagation();
      record.minimized = true;
      winEl.classList.add('hidden');
      renderTaskbar();
    });
    btnMax.addEventListener('click', (e) => { e.stopPropagation(); toggleMax(); });
    btnClose.addEventListener('click', (e) => {
      e.stopPropagation();
      winEl.classList.add('closing');
      setTimeout(() => {
        if (record.cleanup) record.cleanup();
        winEl.remove();
        state.windows.delete(id);
        if (state.activeWindow === id) state.activeWindow = null;
        renderTaskbar();
      }, 115);
    });

    // Drag + Edge Snapping
    let drag = null;
    let rsz = null;
    let snapZone = null;

    titlebar.addEventListener('mousedown', (e) => {
      if (e.target.closest('.win-controls')) return;
      if (record.maximized) {
        record.maximized = false;
        winEl.classList.remove('maximized');
      }
      drag = { sx: e.clientX, sy: e.clientY, ox: winEl.offsetLeft, oy: winEl.offsetTop };
      focusWindow(id);
    });
    resizer.addEventListener('mousedown', (e) => {
      if (record.maximized) return;
      e.stopPropagation();
      rsz = { sx: e.clientX, sy: e.clientY, ow: winEl.offsetWidth, oh: winEl.offsetHeight };
    });

    const onMove = (e) => {
      if (drag) {
        winEl.style.left = `${Math.max(0, drag.ox + (e.clientX - drag.sx))}px`;
        winEl.style.top = `${Math.max(0, drag.oy + (e.clientY - drag.sy))}px`;
        // Detect snap zone
        if (e.clientX <= 14) {
          snapZone = 'left';
          snapGuide.classList.remove('hidden');
          Object.assign(snapGuide.style, { left: '8px', top: '8px', width: 'calc(50% - 12px)', height: 'calc(100% - 72px)' });
        } else if (e.clientX >= window.innerWidth - 14) {
          snapZone = 'right';
          snapGuide.classList.remove('hidden');
          Object.assign(snapGuide.style, { left: 'calc(50% + 4px)', top: '8px', width: 'calc(50% - 12px)', height: 'calc(100% - 72px)' });
        } else if (e.clientY <= 10) {
          snapZone = 'top';
          snapGuide.classList.remove('hidden');
          Object.assign(snapGuide.style, { left: '8px', top: '8px', width: 'calc(100% - 16px)', height: 'calc(100% - 72px)' });
        } else {
          snapZone = null;
          snapGuide.classList.add('hidden');
        }
      } else if (rsz) {
        winEl.style.width = `${Math.max(340, rsz.ow + (e.clientX - rsz.sx))}px`;
        winEl.style.height = `${Math.max(240, rsz.oh + (e.clientY - rsz.sy))}px`;
        if (record.onResize) record.onResize();
      }
    };
    const onUp = () => {
      if (drag && snapZone) {
        snapGuide.classList.add('hidden');
        const workH = window.innerHeight - 72;
        if (snapZone === 'left') {
          Object.assign(winEl.style, { left: '8px', top: '8px', width: `${Math.floor(window.innerWidth / 2) - 12}px`, height: `${workH}px` });
        } else if (snapZone === 'right') {
          const half = Math.floor(window.innerWidth / 2);
          Object.assign(winEl.style, { left: `${half + 4}px`, top: '8px', width: `${half - 12}px`, height: `${workH}px` });
        } else if (snapZone === 'top') {
          record.maximized = true;
          winEl.classList.add('maximized');
        }
        if (record.onResize) setTimeout(record.onResize, 60);
      }
      drag = null; rsz = null; snapZone = null;
    };
    window.addEventListener('mousemove', onMove);
    window.addEventListener('mouseup', onUp);
    const origCleanup = record.cleanup;
    record.cleanup = () => {
      window.removeEventListener('mousemove', onMove);
      window.removeEventListener('mouseup', onUp);
      if (origCleanup) origCleanup();
    };

    focusWindow(id);
    return record;
  }

  function openApp(app, arg) {
    switch (app) {
      case 'terminal': return openTerminal();
      case 'files': return openFiles(arg || '');
      case 'notes': return openNotes(arg || '');
      case 'store': return openStore();
      case 'system': return openSystem();
    }
  }

  // --- Terminal App (Real xterm.js + FitAddon + WS resize) ---
  function openTerminal() {
    const wrap = el('div', 'term-wrap');
    const host = el('div', 'term-host');
    const status = el('div', 'term-status', '<span>Conectando...</span><button class="btn-ghost btn-sm btn-ico" id="term-reconn">' + ico('refresh', 12) + '<span>Reconectar</span></button>');
    wrap.append(host, status);

    let ws = null;
    let term = null;
    let fitAddon = null;
    let resizeObserver = null;

    function sendResize() {
      if (!term || !fitAddon) return;
      try {
        fitAddon.fit();
        if (ws && ws.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows }));
        }
      } catch { /* ignore */ }
    }

    function connect() {
      if (ws) ws.close();
      if (!term && window.Terminal) {
        term = new window.Terminal({
          cursorBlink: true,
          fontSize: 13.5,
          fontFamily: '"Cascadia Code", "JetBrains Mono", Menlo, Consolas, monospace',
          theme: {
            background: '#070b14',
            foreground: '#e2e8f0',
            cursor: '#38bdf8',
            selectionBackground: 'rgba(99,102,241,0.35)',
          },
        });
        if (window.FitAddon && window.FitAddon.FitAddon) {
          fitAddon = new window.FitAddon.FitAddon();
          term.loadAddon(fitAddon);
        }
        term.open(host);
        term.onData((data) => {
          if (ws && ws.readyState === WebSocket.OPEN) ws.send(data);
        });
        resizeObserver = new ResizeObserver(() => sendResize());
        resizeObserver.observe(host);
      }

      const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
      ws = new WebSocket(`${proto}//${location.host}/ws/terminal`);
      status.firstElementChild.textContent = `Conectando a ${state.user.container_name}...`;
      ws.onopen = () => {
        status.firstElementChild.textContent = `${state.user.username}@${state.user.container_name} (sin root)`;
        sendResize();
        if (term) term.focus();
      };
      ws.onmessage = (ev) => {
        if (term) term.write(ev.data);
      };
      ws.onclose = () => {
        status.firstElementChild.textContent = 'Desconectado';
      };
    }

    status.querySelector('#term-reconn').addEventListener('click', connect);

    createWindow({
      id: 'terminal',
      title: `Terminal — ${state.user.username}@${state.user.container_name}`,
      shortTitle: 'Terminal',
      icon: 'terminal',
      width: 720,
      height: 430,
      left: 340,
      top: 110,
      body: wrap,
      onResize: sendResize,
      onClose: () => {
        if (resizeObserver) resizeObserver.disconnect();
        if (ws) ws.close();
        if (term) term.dispose();
      },
    });
    setTimeout(connect, 40);
  }

  // --- File Explorer (Grid/List, filter, context menu, quick preview) ---
  function formatSize(bytes) {
    if (bytes < 1024) return `${bytes} B`;
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  }
  const isImage = (n) => /\.(png|jpe?g|gif|webp)$/i.test(n);
  const isPDF = (n) => /\.pdf$/i.test(n);
  function fileIconInfo(item) {
    if (item.is_dir) return { name: 'folder', cls: 'file-ico-dir' };
    if (isImage(item.name)) return { name: 'image', cls: 'file-ico-img' };
    if (isPDF(item.name) || /\.(txt|md|json|ya?ml|ini|conf|sh|py|go|js|css|html|csv|log)$/i.test(item.name)) {
      return { name: 'fileText', cls: 'file-ico-txt' };
    }
    return { name: 'file', cls: 'file-ico-bin' };
  }

  function openPreview(item) {
    const wrap = el('div', 'preview-wrap');
    const url = `/api/files/preview?path=${encodeURIComponent(item.path)}`;
    if (isImage(item.name)) {
      const img = el('img', 'preview-img');
      img.src = url;
      img.alt = item.name;
      wrap.appendChild(img);
    } else {
      const fr = el('iframe', 'preview-frame');
      fr.src = url;
      wrap.appendChild(fr);
    }
    createWindow({
      id: 'preview-' + item.path,
      title: `Vista previa — ${item.name}`,
      shortTitle: item.name,
      icon: isImage(item.name) ? 'image' : 'fileText',
      width: 700,
      height: 500,
      left: 200,
      top: 60,
      body: wrap,
    });
  }

  function openFiles(startDir = '') {
    let cwd = startDir;
    let viewMode = localStorage.getItem('vlatop_files_view') || 'grid'; // 'grid' | 'list'
    let cachedEntries = [];
    let filterText = '';

    const layout = el('div', 'files-layout');
    const sidebar = el('div', 'files-sidebar');
    const sideItems = [
      { label: 'Inicio', icon: 'home', path: '' },
      { label: 'Documentos', icon: 'folder', path: 'Documentos' },
      { label: 'Notas', icon: 'notes', path: 'Notas' },
    ];
    for (const it of sideItems) {
      const b = el('button', 'side-item', `${ico(it.icon, 15)}<span>${it.label}</span>`);
      b.dataset.dir = it.path;
      b.addEventListener('click', () => loadDir(it.path));
      sidebar.appendChild(b);
    }

    const main = el('div', 'files-main');
    const toolbar = el('div', 'files-toolbar');
    const btnUp = el('button', 'icon-btn', ico('arrowUp', 15));
    btnUp.title = 'Subir nivel';
    const pathBar = el('div', 'files-path', '~');
    const filterInput = el('input', 'files-filter');
    filterInput.type = 'text';
    filterInput.placeholder = 'Filtrar...';
    const btnView = el('button', 'icon-btn', ico(viewMode === 'grid' ? 'list' : 'grid', 15));
    btnView.title = 'Cambiar vista lista/cuadrícula';
    const btnMkdir = el('button', 'btn-ghost btn-sm btn-ico', `${ico('plus', 13)}<span>Carpeta</span>`);
    const btnUpload = el('button', 'btn-primary btn-sm btn-ico', `${ico('upload', 13)}<span>Subir</span>`);
    const fileInput = el('input');
    fileInput.type = 'file';
    fileInput.className = 'hidden';
    toolbar.append(btnUp, pathBar, filterInput, btnView, btnMkdir, btnUpload, fileInput);

    const list = el('div', 'files-list');
    main.append(toolbar, list);
    layout.append(sidebar, main);

    function openItem(item) {
      if (item.is_dir) loadDir(item.path);
      else if (isImage(item.name) || isPDF(item.name)) openPreview(item);
      else openNotes(item.path);
    }

    function showItemMenu(e, item) {
      e.preventDefault();
      e.stopPropagation();
      const items = [
        { icon: isImage(item.name) || isPDF(item.name) ? 'eye' : 'folder', label: 'Abrir', action: () => openItem(item) },
      ];
      if (!item.is_dir) {
        items.push({ icon: 'download', label: 'Descargar', action: () => { window.location = `/api/files/download?path=${encodeURIComponent(item.path)}`; } });
      }
      items.push(
        { icon: 'edit', label: 'Renombrar', action: async () => {
          const newName = prompt('Nuevo nombre:', item.name);
          if (!newName || newName === item.name) return;
          const parent = item.path.includes('/') ? item.path.slice(0, item.path.lastIndexOf('/')) : '';
          const newPath = parent ? `${parent}/${newName}` : newName;
          try {
            await api('/api/files/rename', { method: 'POST', body: JSON.stringify({ old_path: item.path, new_path: newPath }) });
            loadDir(cwd);
          } catch (err) { toast(err.message, 'close'); }
        }},
        'sep',
        { icon: 'trash', label: 'Borrar', danger: true, action: async () => {
          if (!confirm(`¿Borrar "${item.name}"?`)) return;
          try {
            await api('/api/files/delete', { method: 'POST', body: JSON.stringify({ path: item.path }) });
            loadDir(cwd);
          } catch (err) { toast(err.message, 'close'); }
        }},
      );
      showContextMenu(e.clientX, e.clientY, items);
    }

    function renderEntries() {
      const q = filterText.toLowerCase();
      const entries = q ? cachedEntries.filter((e) => e.name.toLowerCase().includes(q)) : cachedEntries;
      list.innerHTML = '';
      if (!entries.length) {
        list.innerHTML = `<div class="empty-state">${q ? 'Sin resultados para este filtro.' : 'Carpeta vacía. Arrastra archivos aquí o haz clic derecho.'}</div>`;
        return;
      }
      if (viewMode === 'grid') {
        const grid = el('div', 'files-grid');
        for (const item of entries) {
          const fi = fileIconInfo(item);
          const tile = el('div', 'file-tile', `<span class="${fi.cls}">${ico(fi.name, 34)}</span><span class="tile-name" title="${escapeHtml(item.name)}">${escapeHtml(item.name)}</span>`);
          tile.addEventListener('dblclick', () => openItem(item));
          tile.addEventListener('contextmenu', (e) => showItemMenu(e, item));
          grid.appendChild(tile);
        }
        list.appendChild(grid);
      } else {
        for (const item of entries) {
          const fi = fileIconInfo(item);
          const row = el('div', 'file-row');
          const iconSpan = el('span', fi.cls, ico(fi.name, 18));
          const name = el('span', 'file-name', escapeHtml(item.name));
          const size = el('span', 'file-size', item.is_dir ? 'Carpeta' : formatSize(item.size));
          const actions = el('div', 'file-actions');
          if (!item.is_dir) {
            const dl = el('button', 'btn-ghost btn-sm', ico('download', 13));
            dl.title = 'Descargar';
            dl.addEventListener('click', (e) => { e.stopPropagation(); window.location = `/api/files/download?path=${encodeURIComponent(item.path)}`; });
            actions.appendChild(dl);
          }
          const del = el('button', 'btn-danger btn-sm', ico('trash', 13));
          del.title = 'Borrar';
          del.addEventListener('click', async (e) => {
            e.stopPropagation();
            if (!confirm(`¿Borrar "${item.name}"?`)) return;
            try { await api('/api/files/delete', { method: 'POST', body: JSON.stringify({ path: item.path }) }); loadDir(cwd); }
            catch (err) { toast(err.message, 'close'); }
          });
          actions.appendChild(del);
          row.addEventListener('dblclick', () => openItem(item));
          row.addEventListener('contextmenu', (e) => showItemMenu(e, item));
          row.append(iconSpan, name, size, actions);
          list.appendChild(row);
        }
      }
    }

    async function loadDir(dir) {
      cwd = dir || '';
      pathBar.textContent = cwd ? `~/${cwd}` : '~';
      sidebar.querySelectorAll('.side-item').forEach((b) => b.classList.toggle('active', b.dataset.dir === cwd));
      list.innerHTML = '<div class="empty-state">Cargando...</div>';
      try {
        const data = await api(`/api/files?path=${encodeURIComponent(cwd)}`);
        cachedEntries = data.entries || [];
        renderEntries();
      } catch (err) {
        list.innerHTML = `<div class="empty-state">Error: ${escapeHtml(err.message)}</div>`;
      }
    }

    async function uploadFile(file) {
      const fd = new FormData();
      fd.append('dir', cwd);
      fd.append('file', file);
      try {
        await api('/api/files/upload', { method: 'POST', body: fd });
        toast(`Subido: ${file.name}`, 'upload');
        loadDir(cwd);
      } catch (err) { toast('Error subiendo: ' + err.message, 'close'); }
    }

    list.addEventListener('contextmenu', (e) => {
      if (e.target.closest('.file-row, .file-tile')) return;
      e.preventDefault();
      showContextMenu(e.clientX, e.clientY, [
        { icon: 'plus', label: 'Nueva carpeta', action: () => btnMkdir.click() },
        { icon: 'notes', label: 'Nueva nota aquí', action: () => { const n = prompt('Nombre:', 'nota.txt'); if (n) openNotes(cwd ? `${cwd}/${n}` : n); } },
        { icon: 'upload', label: 'Subir archivo', action: () => fileInput.click() },
        'sep',
        { icon: 'refresh', label: 'Recargar', action: () => loadDir(cwd) },
      ]);
    });

    btnUp.addEventListener('click', () => {
      if (!cwd) return;
      const idx = cwd.lastIndexOf('/');
      loadDir(idx === -1 ? '' : cwd.slice(0, idx));
    });
    filterInput.addEventListener('input', () => { filterText = filterInput.value.trim(); renderEntries(); });
    btnView.addEventListener('click', () => {
      viewMode = viewMode === 'grid' ? 'list' : 'grid';
      localStorage.setItem('vlatop_files_view', viewMode);
      btnView.innerHTML = ico(viewMode === 'grid' ? 'list' : 'grid', 15);
      renderEntries();
    });
    btnMkdir.addEventListener('click', async () => {
      const name = prompt('Nombre de la nueva carpeta:');
      if (!name) return;
      try { await api('/api/files/mkdir', { method: 'POST', body: JSON.stringify({ path: cwd ? `${cwd}/${name}` : name }) }); loadDir(cwd); }
      catch (err) { toast(err.message, 'close'); }
    });
    btnUpload.addEventListener('click', () => fileInput.click());
    fileInput.addEventListener('change', () => { if (fileInput.files[0]) uploadFile(fileInput.files[0]); fileInput.value = ''; });
    list.addEventListener('dragover', (e) => { e.preventDefault(); list.classList.add('drag-over'); });
    list.addEventListener('dragleave', () => list.classList.remove('drag-over'));
    list.addEventListener('drop', (e) => { e.preventDefault(); list.classList.remove('drag-over'); if (e.dataTransfer.files[0]) uploadFile(e.dataTransfer.files[0]); });

    createWindow({
      id: 'files',
      title: 'Explorador de archivos',
      shortTitle: 'Archivos',
      icon: 'folder',
      width: 720,
      height: 450,
      left: 118,
      top: 38,
      body: layout,
    });
    loadDir(startDir);
  }

  // --- Tabbed Notes Editor ---
  async function openNotes(filePath = '') {
    const winId = 'notes';
    const existing = state.windows.get(winId);
    if (existing) {
      focusWindow(winId);
      if (filePath) existing.openTab(filePath);
      return;
    }

    const tabsData = []; // { path, content, dirty }
    let activeIdx = 0;
    let wrapOn = true;

    const wrap = el('div', 'notes-wrap');
    const tabBar = el('div', 'notes-tabs');
    const bar = el('div', 'notes-bar');
    const pathInput = el('input', 'notes-path-input');
    pathInput.type = 'text';
    pathInput.placeholder = 'Notas/mi_nota.txt';
    const btnNewTab = el('button', 'icon-btn', ico('plus', 14));
    btnNewTab.title = 'Nueva pestaña';
    const btnWrap = el('button', 'icon-btn', ico('wrap', 14));
    btnWrap.title = 'Ajuste de línea';
    const btnSave = el('button', 'btn-primary btn-sm btn-ico', `${ico('check', 13)}<span>Guardar</span>`);
    bar.append(pathInput, btnNewTab, btnWrap, btnSave);

    const editor = el('textarea', 'notes-editor');
    editor.placeholder = 'Escribe aquí tus notas... (Ctrl+S para guardar)';
    const footer = el('div', 'notes-footer', '<span>Listo</span><span>Ln 1, Col 1 · 0 palabras</span>');
    wrap.append(tabBar, bar, editor, footer);

    function currentTab() { return tabsData[activeIdx]; }
    function updateFooter() {
      const t = currentTab();
      const val = editor.value;
      const before = val.slice(0, editor.selectionStart || 0);
      const lines = before.split('\n');
      const ln = lines.length;
      const col = lines[lines.length - 1].length + 1;
      const words = val.trim() ? val.trim().split(/\s+/).length : 0;
      footer.firstElementChild.textContent = t && t.dirty ? 'Cambios sin guardar •' : 'Guardado';
      footer.lastElementChild.textContent = `Ln ${ln}, Col ${col} · ${words} palabras`;
    }
    function renderTabs() {
      tabBar.innerHTML = '';
      tabsData.forEach((t, i) => {
        const name = (t.path || 'sin-titulo.txt').split('/').pop();
        const btn = el('button', 'note-tab' + (i === activeIdx ? ' active' : ''));
        btn.innerHTML = `<span>${escapeHtml(name)}${t.dirty ? ' •' : ''}</span><span class="tab-close">${ico('close', 11)}</span>`;
        btn.addEventListener('click', (e) => {
          if (e.target.closest('.tab-close')) {
            if (tabsData.length === 1) return;
            tabsData.splice(i, 1);
            activeIdx = Math.max(0, Math.min(activeIdx, tabsData.length - 1));
            syncEditor();
          } else {
            activeIdx = i;
            syncEditor();
          }
        });
        tabBar.appendChild(btn);
      });
    }
    function syncEditor() {
      const t = currentTab();
      if (!t) return;
      pathInput.value = t.path;
      editor.value = t.content;
      renderTabs();
      updateFooter();
    }
    async function openTab(p) {
      const existingIdx = tabsData.findIndex((t) => t.path === p);
      if (existingIdx !== -1) {
        activeIdx = existingIdx;
        syncEditor();
        return;
      }
      let content = '';
      if (p) {
        try {
          const data = await api(`/api/files/read?path=${encodeURIComponent(p)}`);
          content = data.content;
        } catch { content = ''; }
      }
      tabsData.push({ path: p || `Notas/nota_${tabsData.length + 1}.txt`, content, dirty: false });
      activeIdx = tabsData.length - 1;
      syncEditor();
    }
    async function saveActive() {
      const t = currentTab();
      if (!t) return;
      t.path = pathInput.value.trim();
      t.content = editor.value;
      if (!t.path) return toast('Indica una ruta para guardar', 'close');
      try {
        await api('/api/files/write', { method: 'POST', body: JSON.stringify({ path: t.path, content: t.content }) });
        t.dirty = false;
        renderTabs();
        updateFooter();
        toast(`Guardado: ${t.path}`);
      } catch (err) { toast('Error al guardar: ' + err.message, 'close'); }
    }

    editor.addEventListener('input', () => { const t = currentTab(); if (t) { t.content = editor.value; t.dirty = true; renderTabs(); } updateFooter(); });
    editor.addEventListener('keyup', updateFooter);
    editor.addEventListener('click', updateFooter);
    editor.addEventListener('keydown', (e) => { if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') { e.preventDefault(); saveActive(); } });
    btnNewTab.addEventListener('click', () => openTab(''));
    btnWrap.addEventListener('click', () => { wrapOn = !wrapOn; editor.classList.toggle('nowrap', !wrapOn); });
    btnSave.addEventListener('click', saveActive);

    const rec = createWindow({
      id: winId,
      title: 'Bloc de notas',
      shortTitle: 'Notas',
      icon: 'notes',
      width: 620,
      height: 430,
      left: 220,
      top: 78,
      body: wrap,
    });
    rec.openTab = openTab;
    openTab(filePath || 'Notas/bienvenida.txt');
  }

  // --- System Info App ---
  async function openSystem() {
    const wrap = el('div', 'sys-wrap', '<div class="empty-state">Cargando estado del sistema...</div>');
    createWindow({
      id: 'system',
      title: 'Sistema — Recursos y cuotas',
      shortTitle: 'Sistema',
      icon: 'system',
      width: 540,
      height: 370,
      left: 260,
      top: 86,
      body: wrap,
    });
    try {
      const data = await api('/api/system/status');
      const st = data.status;
      const ramPct = st.memory_limit_mb ? Math.min(100, Math.round((st.memory_used_mb / st.memory_limit_mb) * 100)) : 0;
      const diskPct = st.disk_limit_gb ? Math.min(100, Math.round((st.disk_used_mb / (st.disk_limit_gb * 1024)) * 100)) : 0;
      wrap.innerHTML = `
        <div class="sys-grid">
          <div class="sys-card"><div class="label">Sistema base</div><div class="value">Debian ${escapeHtml(data.debian)}</div></div>
          <div class="sys-card"><div class="label">Contenedor</div><div class="value">${st.running ? 'Activo' : 'Detenido'}</div></div>
          <div class="sys-card"><div class="label">RAM (límite duro)</div><div class="value">${st.memory_used_mb} / ${st.memory_limit_mb} MB</div><div class="meter"><div class="meter-fill" style="width:${ramPct}%"></div></div></div>
          <div class="sys-card"><div class="label">Disco Btrfs dinámico</div><div class="value">${st.disk_used_mb} MB / ${st.disk_limit_gb} GB</div><div class="meter"><div class="meter-fill" style="width:${diskPct}%"></div></div></div>
          <div class="sys-card"><div class="label">CPU asignada</div><div class="value">${st.cpus} vCPU</div></div>
          <div class="sys-card"><div class="label">Auto-apagado inactividad</div><div class="value">${data.idle_minutes} min</div></div>
        </div>
        <div class="sys-card">
          <div class="label">Usuario / aislamiento</div>
          <div style="margin-top:6px;color:var(--muted);font-size:13px;">
            Usuario: <strong>${escapeHtml(state.user.username)}</strong> (sin privilegios root).<br/>
            Backend: <strong>${escapeHtml(st.mode)}</strong> · Contenedor: <code>${escapeHtml(st.name)}</code>
          </div>
        </div>
      `;
    } catch (err) {
      wrap.innerHTML = `<div class="empty-state">Error: ${escapeHtml(err.message)}</div>`;
    }
  }

  // --- App Store (Polished Play Store style with SVG icons & featured banner) ---
  function openStore() {
    let tab = 'browse';
    let category = 'Todo';
    let query = '';
    const categories = ['Todo', 'Ofimática', 'Utilidades', 'Desarrollo', 'Multimedia', 'Internet'];

    const wrap = el('div', 'store-wrap');
    const top = el('div', 'store-top');
    const tabs = el('div', 'store-tabs');
    const btnBrowse = el('button', 'store-tab active', 'Explorar');
    const btnInst = el('button', 'store-tab', 'Instaladas');
    const btnReq = el('button', 'store-tab', 'Pedir APT');
    tabs.append(btnBrowse, btnInst, btnReq);

    const search = el('input', 'store-search');
    search.type = 'text';
    search.placeholder = 'Buscar apps (libreoffice, htop, git...)';
    top.append(tabs, search);

    const chips = el('div', 'store-chips');
    for (const c of categories) {
      const chip = el('button', 'store-chip' + (c === 'Todo' ? ' active' : ''), c);
      chip.addEventListener('click', () => {
        category = c;
        chips.querySelectorAll('.store-chip').forEach((x) => x.classList.toggle('active', x.textContent === c));
        renderBrowse();
      });
      chips.appendChild(chip);
    }

    const body = el('div', 'store-body');
    wrap.append(top, chips, body);

    function setTab(next) {
      tab = next;
      btnBrowse.classList.toggle('active', tab === 'browse');
      btnInst.classList.toggle('active', tab === 'installed');
      btnReq.classList.toggle('active', tab === 'request');
      chips.classList.toggle('hidden', tab !== 'browse');
      search.classList.toggle('hidden', tab === 'request');
      if (tab === 'request') renderRequests();
      else renderBrowse();
    }
    btnBrowse.addEventListener('click', () => setTab('browse'));
    btnInst.addEventListener('click', () => setTab('installed'));
    btnReq.addEventListener('click', () => setTab('request'));
    let st = null;
    search.addEventListener('input', () => { clearTimeout(st); st = setTimeout(() => { query = search.value.trim(); renderBrowse(); }, 180); });

    async function renderBrowse() {
      body.innerHTML = '<div class="empty-state">Cargando catálogo...</div>';
      const catParam = tab === 'installed' ? 'Instaladas' : category;
      try {
        const data = await api(`/api/store/apps?category=${encodeURIComponent(catParam)}&q=${encodeURIComponent(query)}`);
        const apps = data.apps || [];
        body.innerHTML = '';
        if (tab === 'browse' && category === 'Todo' && !query) {
          body.appendChild(el('div', 'store-banner', `
            <div>
              <h3>Apps autorizadas de Debian</h3>
              <p>Instalación en un clic mediada por vlatop. Las apps gráficas se abren con Xpra bajo demanda sin gastar RAM en reposo.</p>
            </div>
            <span style="color:var(--accent-2);">${ico('sparkle', 30)}</span>
          `));
        }
        if (!apps.length) {
          body.insertAdjacentHTML('beforeend', '<div class="empty-state">No hay aplicaciones en esta vista. Puedes pedir una en "Pedir APT".</div>');
          return;
        }
        const grid = el('div', 'store-grid');
        for (const a of apps) {
          const ci = catIco(a.category);
          const card = el('div', 'app-card');
          card.innerHTML = `
            <div class="app-card-head">
              <div class="app-icon ${ci.cls}">${ico(ci.icon, 20)}</div>
              <div>
                <div class="app-title">${escapeHtml(a.display_name)}</div>
                <div class="app-sub">${escapeHtml(a.category)} · <code>${escapeHtml(a.pkg_name)}</code></div>
              </div>
            </div>
            <div class="app-desc">${escapeHtml(a.description || '')}</div>
          `;
          const foot = el('div', 'app-foot');
          const badge = el('span', a.installed ? 'app-badge' : 'app-sub', a.installed ? 'Instalada' : (a.is_gui ? 'App gráfica' : 'CLI / utilidad'));
          const actions = el('div', 'app-actions');
          if (a.installed && a.is_gui) {
            const btnOpen = el('button', 'btn-open', `${ico('play', 11)}<span>Abrir</span>`);
            btnOpen.addEventListener('click', () => openGUIApp(a));
            actions.appendChild(btnOpen);
          }
          const act = el('button', a.installed ? 'btn-danger btn-sm' : 'btn-install', a.installed ? 'Quitar' : 'Instalar');
          act.addEventListener('click', async () => {
            act.disabled = true;
            act.innerHTML = `${ico('spinner', 12, 'spin')}<span>${a.installed ? 'Quitando...' : 'Instalando...'}</span>`;
            try {
              await api(a.installed ? '/api/store/remove' : '/api/store/install', { method: 'POST', body: JSON.stringify({ pkg_name: a.pkg_name }) });
              toast(a.installed ? `${a.display_name} desinstalada` : `${a.display_name} instalada`);
              renderBrowse();
            } catch (err) {
              toast('Error: ' + err.message, 'close');
              act.disabled = false;
              act.textContent = a.installed ? 'Quitar' : 'Instalar';
            }
          });
          actions.appendChild(act);
          foot.append(badge, actions);
          card.appendChild(foot);
          grid.appendChild(card);
        }
        body.appendChild(grid);
      } catch (err) {
        body.innerHTML = `<div class="empty-state">Error: ${escapeHtml(err.message)}</div>`;
      }
    }

    async function renderRequests() {
      body.innerHTML = `
        <h3 style="margin-bottom:6px;">Solicitar aplicación o repositorio APT</h3>
        <p style="font-size:12px;color:var(--muted);margin-bottom:14px;">
          El enlace nunca se añade automáticamente: pasa primero por revisión del administrador en <code>/admin</code>.
        </p>
        <form id="apt-req-form" class="req-form">
          <input id="req-name" type="text" placeholder="Nombre de la app (ej. Syncthing)" required />
          <input id="req-pkg" type="text" placeholder="Paquete Debian opcional (ej. syncthing)" />
          <input id="req-url" type="text" placeholder="Enlace repositorio APT https://... (opcional)" />
          <textarea id="req-note" rows="2" placeholder="Nota opcional para el administrador"></textarea>
          <button type="submit" class="btn-primary" style="width:fit-content;">Enviar solicitud</button>
        </form>
        <h4 style="margin-bottom:10px;">Mis solicitudes</h4>
        <div id="my-reqs"><div class="empty-state">Cargando...</div></div>
      `;
      body.querySelector('#apt-req-form').addEventListener('submit', async (e) => {
        e.preventDefault();
        try {
          await api('/api/store/requests', {
            method: 'POST',
            body: JSON.stringify({
              app_name: body.querySelector('#req-name').value.trim(),
              pkg_hint: body.querySelector('#req-pkg').value.trim(),
              repo_url: body.querySelector('#req-url').value.trim(),
              note: body.querySelector('#req-note').value.trim(),
            }),
          });
          toast('Solicitud enviada al administrador');
          renderRequests();
        } catch (err) { toast('Error: ' + err.message, 'close'); }
      });
      try {
        const data = await api('/api/store/requests');
        const listEl = body.querySelector('#my-reqs');
        const reqs = data.requests || [];
        if (!reqs.length) { listEl.innerHTML = '<div class="empty-state">Aún no has enviado ninguna solicitud.</div>'; return; }
        listEl.innerHTML = '';
        for (const r of reqs) {
          const item = el('div', 'req-item');
          const cls = r.status === 'approved' ? '' : (r.status === 'rejected' ? 'rejected' : 'pending');
          const label = r.status === 'approved' ? 'Aprobada' : (r.status === 'rejected' ? 'Rechazada' : 'Pendiente');
          item.innerHTML = `<div><strong>${escapeHtml(r.app_name)}</strong><div class="app-sub">${escapeHtml(r.repo_url || r.pkg_hint || '')} ${r.admin_note ? '· Admin: ' + escapeHtml(r.admin_note) : ''}</div></div><span class="app-badge ${cls}">${label}</span>`;
          listEl.appendChild(item);
        }
      } catch (err) { body.querySelector('#my-reqs').innerHTML = `<div class="empty-state">Error: ${escapeHtml(err.message)}</div>`; }
    }

    createWindow({
      id: 'store',
      title: 'App Store — Aplicaciones autorizadas',
      shortTitle: 'App Store',
      icon: 'store',
      width: 800,
      height: 520,
      left: 155,
      top: 46,
      body: wrap,
    });
    renderBrowse();
  }

  // --- On-demand GUI App Window (Xpra seamless via authenticated proxy) ---
  async function openGUIApp(app) {
    const winId = 'gui-' + app.pkg_name;
    if (state.windows.has(winId)) { focusWindow(winId); return; }
    const ci = catIco(app.category);
    const wrap = el('div', 'gui-wrap');
    const bar = el('div', 'gui-bar', `<span>Iniciando ${escapeHtml(app.display_name)} bajo demanda...</span><button class="btn-ghost btn-sm btn-ico" id="gui-reload">${ico('refresh', 12)}<span>Recargar</span></button>`);
    const content = el('div', 'gui-mock', `
      <div class="gui-mock-icon">${ico(ci.icon, 32)}</div>
      <h3>Arrancando Xpra...</h3>
      <p>Preparando sesión gráfica aislada para <strong>${escapeHtml(app.display_name)}</strong> sin permisos root.</p>
    `);
    wrap.append(bar, content);

    let sessionID = '';
    createWindow({
      id: winId,
      title: `${app.display_name} (App gráfica)`,
      shortTitle: app.display_name,
      icon: ci.icon,
      width: 860,
      height: 540,
      left: 110,
      top: 34,
      body: wrap,
      onClose: () => {
        if (sessionID) {
          api('/api/gui/stop', { method: 'POST', body: JSON.stringify({ session_id: sessionID }) }).then(() => refreshStatus()).catch(() => {});
        }
      },
    });

    try {
      const data = await api('/api/gui/launch', { method: 'POST', body: JSON.stringify({ pkg_name: app.pkg_name }) });
      if (!state.windows.has(winId)) return;
      const sess = data.session;
      sessionID = sess.id;
      bar.firstElementChild.textContent = `Xpra :${sess.display} · ${sess.mode} · ${sess.exec_cmd}`;
      if (sess.mode === 'mock') {
        content.innerHTML = `
          <div class="gui-mock-icon">${ico(ci.icon, 32)}</div>
          <h3>${escapeHtml(app.display_name)} — Activa (modo mock)</h3>
          <p>En Incus real aquí se renderiza la ventana HTML5 de <strong>Xpra seamless</strong> a través del proxy autenticado <code>${escapeHtml(data.proxy_url)}</code>.</p>
          <p>Observa el panel de estado: la RAM simulada subió al abrir esta ventana y volverá a bajar en cuanto la cierres.</p>
        `;
      } else {
        const frame = el('iframe', 'gui-frame');
        frame.src = data.proxy_url;
        frame.allow = 'clipboard-read; clipboard-write';
        content.replaceWith(frame);
        bar.querySelector('#gui-reload').addEventListener('click', () => { frame.src = data.proxy_url; });
      }
      refreshStatus();
      toast(`${app.display_name} iniciada (Xpra :${sess.display})`);
    } catch (err) {
      bar.firstElementChild.textContent = 'Error al iniciar';
      content.innerHTML = `<div class="gui-mock-icon">${ico('close', 28)}</div><h3>No se pudo abrir ${escapeHtml(app.display_name)}</h3><p>${escapeHtml(err.message)}</p>`;
    }
  }

  boot();
})();
