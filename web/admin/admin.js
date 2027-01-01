(() => {
  const $ = (s) => document.querySelector(s);

  function esc(s) {
    return String(s).replace(/[&<>"']/g, (c) => ({
      '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
    }[c]));
  }

  function toast(msg) {
    const t = document.createElement('div');
    t.className = 'toast';
    t.textContent = msg;
    $('#toast-container').appendChild(t);
    setTimeout(() => t.remove(), 3200);
  }

  async function api(url, opts = {}) {
    const headers = opts.headers || {};
    if (opts.body && !headers['Content-Type']) headers['Content-Type'] = 'application/json';
    const res = await fetch(url, { ...opts, headers });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
    return data;
  }

  function fmtDate(unix) {
    if (!unix) return '—';
    return new Date(unix * 1000).toLocaleString('es-ES', { dateStyle: 'short', timeStyle: 'short' });
  }

  async function checkAuth() {
    const me = await api('/api/admin/me');
    if (me.authenticated) {
      $('#admin-login').classList.add('hidden');
      $('#admin-app').classList.remove('hidden');
      loadOverview();
    } else {
      $('#admin-login').classList.remove('hidden');
      $('#admin-app').classList.add('hidden');
    }
  }

  async function loadOverview() {
    try {
      const d = await api('/api/admin/overview');
      $('#admin-stats').innerHTML = `
        <div class="sys-card"><div class="label">Debian fijada</div><div class="value">${esc(d.debian_release)}</div></div>
        <div class="sys-card"><div class="label">Pool de almacenamiento</div><div class="value">${esc(d.storage_driver)} (${esc(d.storage_pool)})</div></div>
        <div class="sys-card"><div class="label">Auto-apagado</div><div class="value">${d.idle_minutes} min</div></div>
        <div class="sys-card"><div class="label">Modo runtime</div><div class="value">${esc(d.mode)}</div></div>
      `;
      $('#u-disk').value = d.default_disk_gb;
      $('#u-ram').value = d.default_memory_mb;
      $('#u-cpu').value = d.default_cpus;
      $('#s-idle').value = d.idle_minutes;

      const sel = $('#s-debian');
      sel.innerHTML = '';
      for (const rel of d.debian_choices || [d.debian_release]) {
        const opt = document.createElement('option');
        opt.value = rel;
        opt.textContent = rel;
        if (rel === d.debian_release) opt.selected = true;
        sel.appendChild(opt);
      }

      const tbody = $('#users-tbody');
      tbody.innerHTML = '';
      if (!d.users.length) {
        tbody.innerHTML = '<tr><td colspan="7" style="color:var(--muted);text-align:center;">No hay usuarios aún.</td></tr>';
      }
      for (const u of d.users) {
        const st = u.status;
        const tr = document.createElement('tr');
        tr.innerHTML = `
          <td><strong>${esc(u.username)}</strong></td>
          <td><code>${esc(u.container_name)}</code></td>
          <td><span class="pill ${st.running ? 'on' : 'off'}">${st.running ? 'Activo' : 'Detenido'}</span></td>
          <td>${st.memory_used_mb} / ${u.memory_mb} MB</td>
          <td>${u.cpus} vCPU</td>
          <td>${st.disk_used_mb} MB / ${u.disk_gb} GB</td>
          <td>
            <div class="row-actions">
              <button class="btn-ghost btn-sm" data-power="${u.id}" data-act="${st.running ? 'stop' : 'start'}">${st.running ? 'Apagar' : 'Iniciar'}</button>
              <button class="btn-ghost btn-sm" data-edit="${u.id}" data-ram="${u.memory_mb}" data-cpu="${u.cpus}" data-disk="${u.disk_gb}">Cuotas</button>
              <button class="btn-danger btn-sm" data-del="${u.id}" data-name="${esc(u.username)}">Borrar</button>
            </div>
          </td>
        `;
        tbody.appendChild(tr);
      }

      tbody.querySelectorAll('[data-power]').forEach((btn) => {
        btn.addEventListener('click', async () => {
          try {
            await api(`/api/admin/users/${btn.dataset.power}/power`, {
              method: 'POST',
              body: JSON.stringify({ action: btn.dataset.act }),
            });
            toast('Estado actualizado');
            loadOverview();
          } catch (e) { toast(e.message); }
        });
      });

      tbody.querySelectorAll('[data-edit]').forEach((btn) => {
        btn.addEventListener('click', async () => {
          const ram = prompt('RAM máxima (MB):', btn.dataset.ram);
          if (ram === null) return;
          const cpu = prompt('CPUs (vCPU):', btn.dataset.cpu);
          if (cpu === null) return;
          const disk = prompt('Disco Btrfs (GB):', btn.dataset.disk);
          if (disk === null) return;
          try {
            await api(`/api/admin/users/${btn.dataset.edit}`, {
              method: 'PATCH',
              body: JSON.stringify({ memory_mb: +ram, cpus: +cpu, disk_gb: +disk }),
            });
            toast('Cuotas actualizadas');
            loadOverview();
          } catch (e) { toast(e.message); }
        });
      });

      tbody.querySelectorAll('[data-del]').forEach((btn) => {
        btn.addEventListener('click', async () => {
          if (!confirm(`¿Eliminar usuario "${btn.dataset.name}" y su contenedor/datos?`)) return;
          try {
            await api(`/api/admin/users/${btn.dataset.del}`, { method: 'DELETE' });
            toast('Usuario eliminado');
            loadOverview();
          } catch (e) { toast(e.message); }
        });
      });

      const tokBody = $('#tokens-tbody');
      tokBody.innerHTML = '';
      for (const t of d.tokens || []) {
        const revoked = t.revoked_at > 0;
        const expired = t.expires_at * 1000 < Date.now();
        const badge = revoked ? '<span class="pill rev">Revocado</span>' : (expired ? '<span class="pill off">Caducado</span>' : '<span class="pill on">Activo</span>');
        const tr = document.createElement('tr');
        tr.innerHTML = `
          <td>${t.id}</td>
          <td>${esc(t.label)}</td>
          <td>${fmtDate(t.created_at)}</td>
          <td>${fmtDate(t.expires_at)}</td>
          <td>${badge}</td>
          <td>${(!revoked && !expired) ? `<button class="btn-danger btn-sm" data-rev="${t.id}">Revocar</button>` : ''}</td>
        `;
        tokBody.appendChild(tr);
      }
      tokBody.querySelectorAll('[data-rev]').forEach((btn) => {
        btn.addEventListener('click', async () => {
          try {
            await api(`/api/admin/tokens/${btn.dataset.rev}/revoke`, { method: 'POST' });
            toast('Token revocado');
            loadOverview();
          } catch (e) { toast(e.message); }
        });
      });
      loadStoreAdmin();
    } catch (e) {
      toast('Error cargando panel: ' + e.message);
    }
  }

  async function loadStoreAdmin() {
    try {
      const d = await api('/api/admin/store');

      const reqBody = $('#apt-reqs-tbody');
      reqBody.innerHTML = '';
      if (!d.requests.length) {
        reqBody.innerHTML = '<tr><td colspan="6" style="color:var(--muted);text-align:center;">Sin solicitudes APT.</td></tr>';
      }
      for (const r of d.requests) {
        const badge = r.status === 'approved' ? '<span class="pill on">Aprobada</span>' : (r.status === 'rejected' ? '<span class="pill rev">Rechazada</span>' : '<span class="pill off">Pendiente</span>');
        const tr = document.createElement('tr');
        tr.innerHTML = `
          <td>${esc(r.username || '')}</td>
          <td><strong>${esc(r.app_name)}</strong><div style="font-size:11px;color:var(--muted);">${esc(r.note || '')}</div></td>
          <td><code>${esc(r.pkg_hint || '—')}</code></td>
          <td style="max-width:220px;overflow:hidden;text-overflow:ellipsis;"><code>${esc(r.repo_url || 'oficial')}</code></td>
          <td>${badge}</td>
          <td>${r.status === 'pending' ? `
            <div class="row-actions">
              <button class="btn-primary btn-sm" data-app-req="${r.id}" data-pkg="${esc(r.pkg_hint || '')}" data-url="${esc(r.repo_url || '')}">Aprobar</button>
              <button class="btn-danger btn-sm" data-rej-req="${r.id}">Rechazar</button>
            </div>` : ''}</td>
        `;
        reqBody.appendChild(tr);
      }

      reqBody.querySelectorAll('[data-app-req]').forEach((btn) => {
        btn.addEventListener('click', async () => {
          const pkg = prompt('Nombre exacto del paquete Debian a habilitar:', btn.dataset.pkg);
          if (pkg === null) return;
          let gpg = '';
          if (btn.dataset.url) {
            gpg = prompt('URL https:// de la clave GPG (opcional, recomendado signed-by):', '') || '';
          }
          try {
            await api(`/api/admin/store/requests/${btn.dataset.appReq}/review`, {
              method: 'POST',
              body: JSON.stringify({ action: 'approve', pkg_name: pkg.trim(), gpg_key_url: gpg.trim(), category: 'Utilidades' }),
            });
            toast('Solicitud aprobada y añadida a la tienda');
            loadStoreAdmin();
          } catch (e) { toast(e.message); }
        });
      });

      reqBody.querySelectorAll('[data-rej-req]').forEach((btn) => {
        btn.addEventListener('click', async () => {
          const note = prompt('Motivo del rechazo (opcional):', '') || '';
          try {
            await api(`/api/admin/store/requests/${btn.dataset.rejReq}/review`, {
              method: 'POST',
              body: JSON.stringify({ action: 'reject', admin_note: note }),
            });
            toast('Solicitud rechazada');
            loadStoreAdmin();
          } catch (e) { toast(e.message); }
        });
      });

      const appBody = $('#store-apps-tbody');
      appBody.innerHTML = '';
      for (const a of d.apps) {
        const tr = document.createElement('tr');
        tr.innerHTML = `
          <td>${esc(a.icon || '📦')} <strong>${esc(a.display_name)}</strong></td>
          <td><code>${esc(a.pkg_name)}</code></td>
          <td>${esc(a.category)}</td>
          <td><span class="pill ${a.blocked ? 'rev' : 'on'}">${a.blocked ? 'Bloqueada' : 'Activa'}</span></td>
          <td><button class="btn-ghost btn-sm" data-toggle-app="${a.id}" data-blk="${a.blocked ? '0' : '1'}">${a.blocked ? 'Permitir' : 'Bloquear'}</button></td>
        `;
        appBody.appendChild(tr);
      }
      appBody.querySelectorAll('[data-toggle-app]').forEach((btn) => {
        btn.addEventListener('click', async () => {
          try {
            await api(`/api/admin/store/apps/${btn.dataset.toggleApp}`, {
              method: 'PATCH',
              body: JSON.stringify({ blocked: btn.dataset.blk === '1' }),
            });
            toast('Estado de app actualizado');
            loadStoreAdmin();
          } catch (e) { toast(e.message); }
        });
      });

      const repoBody = $('#apt-repos-tbody');
      repoBody.innerHTML = '';
      if (!d.repos.length) {
        repoBody.innerHTML = '<tr><td colspan="5" style="color:var(--muted);text-align:center;">Sin repositorios externos añadidos.</td></tr>';
      }
      for (const rp of d.repos) {
        const tr = document.createElement('tr');
        tr.innerHTML = `
          <td><strong>${esc(rp.name)}</strong></td>
          <td><code>${esc(rp.repo_url)}</code></td>
          <td>${esc(rp.suite)} / ${esc(rp.components)}</td>
          <td><span class="pill ${rp.status === 'active' ? 'on' : 'rev'}">${rp.status === 'active' ? 'Activo' : 'Revocado'}</span></td>
          <td>${rp.status === 'active' ? `<button class="btn-danger btn-sm" data-rev-repo="${rp.id}">Revocar</button>` : ''}</td>
        `;
        repoBody.appendChild(tr);
      }
      repoBody.querySelectorAll('[data-rev-repo]').forEach((btn) => {
        btn.addEventListener('click', async () => {
          if (!confirm('¿Revocar este repositorio y bloquear sus apps?')) return;
          try {
            await api(`/api/admin/store/repos/${btn.dataset.revRepo}`, { method: 'DELETE' });
            toast('Repositorio revocado');
            loadStoreAdmin();
          } catch (e) { toast(e.message); }
        });
      });
    } catch (e) {
      toast('Error cargando tienda: ' + e.message);
    }
  }

  $('#add-app-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    try {
      await api('/api/admin/store/apps', {
        method: 'POST',
        body: JSON.stringify({
          pkg_name: $('#app-pkg').value.trim(),
          display_name: $('#app-title').value.trim(),
          category: $('#app-cat').value,
          icon: $('#app-icon').value.trim() || '📦',
        }),
      });
      $('#app-pkg').value = '';
      $('#app-title').value = '';
      toast('App añadida a la tienda');
      loadStoreAdmin();
    } catch (e2) { toast(e2.message); }
  });

  $('#token-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    const err = $('#admin-error');
    err.classList.add('hidden');
    try {
      await api('/api/admin/auth', {
        method: 'POST',
        body: JSON.stringify({ token: $('#admin-token-input').value.trim() }),
      });
      $('#admin-token-input').value = '';
      checkAuth();
    } catch (e2) {
      err.textContent = e2.message;
      err.classList.remove('hidden');
    }
  });

  $('#create-user-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    try {
      await api('/api/admin/users', {
        method: 'POST',
        body: JSON.stringify({
          username: $('#u-name').value.trim(),
          password: $('#u-pass').value,
          disk_gb: +$('#u-disk').value,
          memory_mb: +$('#u-ram').value,
          cpus: +$('#u-cpu').value,
        }),
      });
      $('#u-name').value = '';
      $('#u-pass').value = '';
      toast('Usuario creado');
      loadOverview();
    } catch (e2) { toast(e2.message); }
  });

  $('#settings-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    try {
      await api('/api/admin/settings', {
        method: 'PATCH',
        body: JSON.stringify({
          debian_release: $('#s-debian').value,
          idle_minutes: +$('#s-idle').value,
        }),
      });
      toast('Ajustes guardados');
      loadOverview();
    } catch (e2) { toast(e2.message); }
  });

  $('#admin-refresh').addEventListener('click', loadOverview);
  $('#admin-logout').addEventListener('click', async () => {
    await api('/api/admin/logout', { method: 'POST' }).catch(() => {});
    checkAuth();
  });

  checkAuth();
})();
