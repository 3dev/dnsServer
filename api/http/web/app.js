'use strict';

const RECORD_TYPES = ['A', 'AAAA', 'CNAME', 'TXT', 'MX', 'NS', 'SRV', 'PTR'];
const VALUE_PLACEHOLDERS = {
  A: '192.168.1.10',
  AAAA: '2001:db8::1',
  CNAME: 'target.example.local',
  TXT: 'v=spf1 -all',
  MX: 'mail.example.local',
  NS: 'ns1.example.local',
  SRV: 'service.example.local',
  PTR: 'host.example.local',
};

const state = {
  domains: [],
  health: null,
  editingId: null,
  deleteTarget: null,
  searchTimer: null,
};

const els = {
  status: document.getElementById('server-status'),
  tbody: document.getElementById('domains-tbody'),
  empty: document.getElementById('empty-state'),
  banner: document.getElementById('banner'),
  search: document.getElementById('search-input'),
  themeToggleBtn: document.getElementById('theme-toggle-btn'),
  addDomainBtn: document.getElementById('add-domain-btn'),
  openUpstreamBtn: document.getElementById('open-upstream-btn'),

  domainDialog: document.getElementById('domain-dialog'),
  domainDialogTitle: document.getElementById('domain-dialog-title'),
  domainForm: document.getElementById('domain-form'),
  domainFormError: document.getElementById('domain-form-error'),
  domainName: document.getElementById('domain-name'),
  domainEnabled: document.getElementById('domain-enabled'),
  domainNotes: document.getElementById('domain-notes'),
  recordsList: document.getElementById('records-list'),
  addRecordBtn: document.getElementById('add-record-btn'),
  domainCloseBtn: document.getElementById('domain-close-btn'),
  domainCancelBtn: document.getElementById('domain-cancel-btn'),

  deleteDialog: document.getElementById('delete-dialog'),
  deleteBody: document.getElementById('delete-dialog-body'),

  upstreamDialog: document.getElementById('upstream-dialog'),
  upstreamForm: document.getElementById('upstream-form'),
  upstreamError: document.getElementById('upstream-form-error'),
  upstreamEnabled: document.getElementById('upstream-enabled'),
  upstreamAddress: document.getElementById('upstream-address'),
  upstreamCloseBtn: document.getElementById('upstream-close-btn'),
  upstreamCancelBtn: document.getElementById('upstream-cancel-btn'),

  lookupForm: document.getElementById('lookup-form'),
  lookupName: document.getElementById('lookup-name'),
  lookupType: document.getElementById('lookup-type'),
  lookupResult: document.getElementById('lookup-result'),
  lookupBadge: document.getElementById('lookup-badge'),
  lookupDig: document.getElementById('lookup-dig'),
  lookupAnswers: document.getElementById('lookup-answers'),
  copyDigBtn: document.getElementById('copy-dig-btn'),

  announcer: document.getElementById('aria-announcer'),
};

// --- ARIA validation synchronization (following post-interaction validation pattern) ---
const flaggedFields = new WeakSet();
const announcedFields = new WeakSet();
let announceTimer = null;
let lastAnnouncedEl = null;

function linkError(el, shown) {
  const errorId = el.dataset?.error;
  if (!errorId) return;
  const ids = (el.getAttribute('aria-describedby') || '')
    .split(/\s+/)
    .filter((id) => id && id !== errorId);
  if (shown) ids.push(errorId);
  if (ids.length) el.setAttribute('aria-describedby', ids.join(' '));
  else el.removeAttribute('aria-describedby');
}

function spokenText(node) {
  const copy = node.cloneNode(true);
  copy.querySelectorAll('[aria-hidden="true"]').forEach((n) => n.remove());
  copy.querySelectorAll('[role="img"][aria-label]').forEach((n) => {
    n.replaceWith(`${n.getAttribute('aria-label')}: `);
  });
  return copy.textContent.replace(/\s+/g, ' ').trim();
}

function announceError(el) {
  const errorEl = document.getElementById(el.dataset.error);
  if (!errorEl) return;
  const label = el.labels?.[0] ? `${spokenText(el.labels[0])}: ` : '';
  clearTimeout(announceTimer);
  els.announcer.textContent = '';
  lastAnnouncedEl = el;
  announceTimer = setTimeout(() => {
    els.announcer.textContent = label + spokenText(errorEl);
  }, 500);
}

function syncAria(el, announce = false) {
  if (!el.matches?.('input, select, textarea')) return;
  let isInvalid = false;
  try {
    isInvalid = el.matches(':user-invalid');
  } catch {
    isInvalid = el.classList.contains('user-invalid-fallback');
  }

  if (isInvalid) {
    if (announce && !announcedFields.has(el)) {
      announceError(el);
      announcedFields.add(el);
    }
    el.setAttribute('aria-invalid', 'true');
    linkError(el, true);
    flaggedFields.add(el);
  } else if (flaggedFields.has(el) || el.getAttribute('aria-invalid') !== 'true') {
    el.setAttribute('aria-invalid', 'false');
    linkError(el, false);
    flaggedFields.delete(el);
    announcedFields.delete(el);
    if (lastAnnouncedEl === el) {
      clearTimeout(announceTimer);
      els.announcer.textContent = '';
    }
  }
}

document.querySelectorAll('input, select, textarea').forEach((el) => syncAria(el));
document.addEventListener('blur', (e) => syncAria(e.target, true), true);
document.addEventListener('input', (e) => {
  if (e.target.hasAttribute?.('aria-invalid')) syncAria(e.target);
});
document.addEventListener('change', (e) => syncAria(e.target, true), true);
document.addEventListener('invalid', (e) => {
  announcedFields.add(e.target);
  syncAria(e.target);
}, true);
document.addEventListener('reset', (e) => {
  setTimeout(() => [...(e.target.elements || [])].forEach((el) => syncAria(el)));
}, true);

// --- API helper ---
async function apiFetch(path, options = {}) {
  const res = await fetch(path, {
    headers: { 'Content-Type': 'application/json', ...(options.headers || {}) },
    ...options,
  });
  if (res.status === 204) return null;
  let data = null;
  try {
    data = await res.json();
  } catch {
    data = null;
  }
  if (!res.ok) {
    const msg = data?.message || data?.detail || `Request failed (${res.status})`;
    throw new Error(msg);
  }
  return data;
}

function showBanner(msg, isError = false) {
  els.banner.textContent = msg;
  els.banner.classList.toggle('is-error', isError);
  els.banner.hidden = false;
  if (!isError) {
    setTimeout(() => {
      if (els.banner.textContent === msg) els.banner.hidden = true;
    }, 4000);
  }
}

function dnsPortFromAddr(addr) {
  if (!addr) return '53';
  const idx = addr.lastIndexOf(':');
  return idx >= 0 ? addr.slice(idx + 1) : '53';
}

// --- Load & Render ---
async function refreshHealth() {
  try {
    const h = await apiFetch('/api/v1/health');
    state.health = h;
    const mode = h.upstream_enabled
      ? `forwarding unknown to ${h.upstream_addr}`
      : 'authoritative-only';
    els.status.textContent = `Listening on ${h.dns_addr} · ${h.domains_count} domain(s) · ${mode}`;
  } catch (err) {
    els.status.textContent = `Health check failed: ${err.message}`;
  }
}

async function loadDomains(query = '') {
  try {
    const qs = query ? `?q=${encodeURIComponent(query)}` : '';
    const domains = await apiFetch(`/api/v1/domains${qs}`);
    state.domains = Array.isArray(domains) ? domains : [];
    renderDomains();
  } catch (err) {
    showBanner(`Failed to load domains: ${err.message}`, true);
  }
}

function formatChipValue(rec) {
  if (rec.type === 'MX') return `${rec.priority ?? 0} ${rec.value}`;
  if (rec.type === 'SRV') return `${rec.priority ?? 0} ${rec.weight ?? 0} ${rec.port ?? 0} ${rec.value}`;
  return rec.value;
}

function resolveRecordFQDN(host, domainName) {
  const zone = (domainName || '').trim().toLowerCase().replace(/\.+$/, '');
  let h = (host || '').trim().toLowerCase();
  if (!h || h === '@') return zone || '@';
  h = h.replace(/\.+$/, '');
  if (!h) return zone || '@';
  if (zone && (h === zone || h.endsWith(`.${zone}`))) {
    const rel = h === zone ? '' : h.slice(0, -(zone.length + 1));
    return rel ? `${rel}.${zone}` : zone;
  }
  return zone ? `${h}.${zone}` : h;
}

function updateAllFQDNPreviews() {
  const zone = els.domainName.value;
  for (const row of els.recordsList.querySelectorAll('.record-row')) {
    const hostInput = row.querySelector('.rec-host');
    const preview = row.querySelector('.record-fqdn-preview');
    if (preview) {
      preview.textContent = `→ ${resolveRecordFQDN(hostInput.value, zone)}`;
    }
  }
}

function renderDomains() {
  els.tbody.textContent = '';
  if (state.domains.length === 0) {
    els.empty.hidden = false;
    return;
  }
  els.empty.hidden = true;

  for (const d of state.domains) {
    const tr = document.createElement('tr');

    const nameTh = document.createElement('th');
    nameTh.scope = 'row';
    nameTh.textContent = d.name;
    if (d.notes) {
      const noteSpan = document.createElement('span');
      noteSpan.className = 'domain-notes';
      noteSpan.textContent = d.notes;
      nameTh.appendChild(noteSpan);
    }
    tr.appendChild(nameTh);

    const recTd = document.createElement('td');
    const chips = document.createElement('div');
    chips.className = 'record-chips';
    const recs = Array.isArray(d.records) ? d.records : [];
    if (recs.length === 0) {
      const none = document.createElement('span');
      none.className = 'hint';
      none.textContent = 'No records';
      chips.appendChild(none);
    } else {
      for (const r of recs) {
        const hostLabel = r.host || '@';
        const fqdn = resolveRecordFQDN(hostLabel, d.name);
        const chip = document.createElement('span');
        chip.className = 'chip';
        chip.title = `${fqdn} ${r.type} ${formatChipValue(r)} (TTL ${r.ttl})`;
        const t = document.createElement('span');
        t.className = 'chip-type';
        t.textContent = r.type;
        const h = document.createElement('span');
        h.className = 'chip-host';
        h.textContent = hostLabel;
        const v = document.createElement('span');
        v.textContent = `→ ${formatChipValue(r)}`;
        chip.append(t, h, v);
        chips.appendChild(chip);
      }
    }
    recTd.appendChild(chips);
    tr.appendChild(recTd);

    const statusTd = document.createElement('td');
    const badge = document.createElement('span');
    badge.className = d.enabled ? 'badge' : 'badge is-off';
    badge.textContent = d.enabled ? 'Enabled' : 'Disabled';
    statusTd.appendChild(badge);
    tr.appendChild(statusTd);

    const actTd = document.createElement('td');
    const actions = document.createElement('div');
    actions.className = 'row-actions';

    const testBtn = document.createElement('button');
    testBtn.type = 'button';
    testBtn.className = 'btn btn-ghost btn-sm';
    testBtn.textContent = 'Test';
    testBtn.addEventListener('click', () => {
      const firstRec = recs[0];
      const fqdn = firstRec ? resolveRecordFQDN(firstRec.host, d.name) : d.name;
      const queryName = fqdn.startsWith('*.') ? `test.${fqdn.slice(2)}` : fqdn;
      els.lookupName.value = queryName;
      els.lookupType.value = firstRec?.type || 'A';
      runLookup();
    });

    const editBtn = document.createElement('button');
    editBtn.type = 'button';
    editBtn.className = 'btn btn-secondary btn-sm';
    editBtn.textContent = 'Edit';
    editBtn.addEventListener('click', () => openDomainDialog(d));

    const delBtn = document.createElement('button');
    delBtn.type = 'button';
    delBtn.className = 'btn btn-ghost btn-sm';
    delBtn.textContent = 'Delete';
    delBtn.addEventListener('click', () => openDeleteDialog(d));

    actions.append(testBtn, editBtn, delBtn);
    actTd.appendChild(actions);
    tr.appendChild(actTd);

    els.tbody.appendChild(tr);
  }
}

// --- Domain Editor Dialog ---
function createRecordRow(rec = { host: '', type: 'A', value: '', ttl: 300, priority: 10, weight: 0, port: 0 }) {
  const row = document.createElement('div');
  row.className = 'record-row';

  const typeCell = document.createElement('div');
  const typeLabel = document.createElement('label');
  typeLabel.textContent = 'Type';
  const typeSelect = document.createElement('select');
  typeSelect.className = 'rec-type';
  for (const rt of RECORD_TYPES) {
    const opt = document.createElement('option');
    opt.value = rt;
    opt.textContent = rt;
    if (rt === rec.type) opt.selected = true;
    typeSelect.appendChild(opt);
  }
  typeCell.append(typeLabel, typeSelect);

  const hostCell = document.createElement('div');
  const hostLabel = document.createElement('label');
  hostLabel.textContent = 'Host (optional)';
  const hostInput = document.createElement('input');
  hostInput.type = 'text';
  hostInput.className = 'rec-host';
  hostInput.placeholder = '@ (root), dl, *';
  hostInput.value = rec.host && rec.host !== '@' ? rec.host : '';
  hostCell.append(hostLabel, hostInput);

  const valCell = document.createElement('div');
  valCell.className = 'record-val-cell';
  const valLabel = document.createElement('label');
  valLabel.textContent = 'Value / Target';
  const valInput = document.createElement('input');
  valInput.type = 'text';
  valInput.className = 'rec-value';
  valInput.required = true;
  valInput.value = rec.value || '';
  valInput.placeholder = VALUE_PLACEHOLDERS[rec.type] || '';
  valCell.append(valLabel, valInput);

  const ttlCell = document.createElement('div');
  const ttlLabel = document.createElement('label');
  ttlLabel.textContent = 'TTL (s)';
  const ttlInput = document.createElement('input');
  ttlInput.type = 'number';
  ttlInput.className = 'rec-ttl';
  ttlInput.min = '1';
  ttlInput.max = '604800';
  ttlInput.value = String(rec.ttl || 300);
  ttlCell.append(ttlLabel, ttlInput);

  const rmCell = document.createElement('div');
  const rmLabel = document.createElement('label');
  rmLabel.textContent = '\u00a0';
  const rmBtn = document.createElement('button');
  rmBtn.type = 'button';
  rmBtn.className = 'btn btn-ghost btn-sm';
  rmBtn.textContent = 'Remove';
  rmBtn.addEventListener('click', () => row.remove());
  rmCell.append(rmLabel, rmBtn);

  const extra = document.createElement('div');
  extra.className = 'record-extra';

  const prioCell = document.createElement('div');
  const prioLabel = document.createElement('label');
  prioLabel.textContent = 'Priority';
  const prioInput = document.createElement('input');
  prioInput.type = 'number';
  prioInput.className = 'rec-priority';
  prioInput.min = '0';
  prioInput.max = '65535';
  prioInput.value = String(rec.priority ?? 10);
  prioCell.append(prioLabel, prioInput);

  const weightCell = document.createElement('div');
  const weightLabel = document.createElement('label');
  weightLabel.textContent = 'Weight';
  const weightInput = document.createElement('input');
  weightInput.type = 'number';
  weightInput.className = 'rec-weight';
  weightInput.min = '0';
  weightInput.max = '65535';
  weightInput.value = String(rec.weight ?? 0);
  weightCell.append(weightLabel, weightInput);

  const portCell = document.createElement('div');
  const portLabel = document.createElement('label');
  portLabel.textContent = 'Port';
  const portInput = document.createElement('input');
  portInput.type = 'number';
  portInput.className = 'rec-port';
  portInput.min = '0';
  portInput.max = '65535';
  portInput.value = String(rec.port ?? 0);
  portCell.append(portLabel, portInput);

  extra.append(prioCell, weightCell, portCell);

  const preview = document.createElement('div');
  preview.className = 'record-fqdn-preview';
  const updatePreview = () => {
    preview.textContent = `→ ${resolveRecordFQDN(hostInput.value, els.domainName.value)}`;
  };
  hostInput.addEventListener('input', updatePreview);

  const updateExtra = () => {
    const rt = typeSelect.value;
    valInput.placeholder = VALUE_PLACEHOLDERS[rt] || '';
    const isMX = rt === 'MX';
    const isSRV = rt === 'SRV';
    extra.hidden = !isMX && !isSRV;
    weightCell.hidden = !isSRV;
    portCell.hidden = !isSRV;
  };
  typeSelect.addEventListener('change', updateExtra);
  updateExtra();
  updatePreview();

  row.append(typeCell, hostCell, valCell, ttlCell, rmCell, extra, preview);
  return row;
}

function openDomainDialog(domain = null) {
  state.editingId = domain ? domain.id : null;
  els.domainDialogTitle.textContent = domain ? `Edit ${domain.name}` : 'Add Domain';
  els.domainFormError.hidden = true;
  els.domainFormError.textContent = '';

  els.domainForm.reset();
  els.domainName.value = domain ? domain.name : '';
  els.domainEnabled.checked = domain ? Boolean(domain.enabled) : true;
  els.domainNotes.value = domain?.notes || '';

  els.recordsList.textContent = '';
  const recs = domain?.records?.length ? domain.records : [{ host: '', type: 'A', value: '', ttl: 300 }];
  for (const r of recs) {
    els.recordsList.appendChild(createRecordRow(r));
  }
  updateAllFQDNPreviews();

  els.domainDialog.showModal();
}

function collectRecords() {
  const rows = els.recordsList.querySelectorAll('.record-row');
  return [...rows].map((row) => {
    const host = row.querySelector('.rec-host').value.trim();
    const type = row.querySelector('.rec-type').value;
    const value = row.querySelector('.rec-value').value.trim();
    const ttl = Number.parseInt(row.querySelector('.rec-ttl').value, 10) || 300;
    const rec = { host, type, value, ttl };
    if (type === 'MX' || type === 'SRV') {
      rec.priority = Number.parseInt(row.querySelector('.rec-priority').value, 10) || 0;
    }
    if (type === 'SRV') {
      rec.weight = Number.parseInt(row.querySelector('.rec-weight').value, 10) || 0;
      rec.port = Number.parseInt(row.querySelector('.rec-port').value, 10) || 0;
    }
    return rec;
  });
}

els.domainForm.addEventListener('submit', async (e) => {
  e.preventDefault();
  els.domainFormError.hidden = true;

  if (!els.domainForm.checkValidity()) {
    els.domainForm.reportValidity();
    return;
  }

  const payload = {
    name: els.domainName.value.trim(),
    enabled: els.domainEnabled.checked,
    notes: els.domainNotes.value.trim(),
    records: collectRecords(),
  };

  try {
    if (state.editingId) {
      await apiFetch(`/api/v1/domains/${encodeURIComponent(state.editingId)}`, {
        method: 'PUT',
        body: JSON.stringify(payload),
      });
      showBanner(`Saved ${payload.name} — changes are live on the DNS server.`);
    } else {
      await apiFetch('/api/v1/domains', {
        method: 'POST',
        body: JSON.stringify(payload),
      });
      showBanner(`Added ${payload.name} — now resolvable via the DNS server.`);
    }
    els.domainDialog.close('saved');
    await Promise.all([loadDomains(els.search.value), refreshHealth()]);
  } catch (err) {
    els.domainFormError.textContent = err.message;
    els.domainFormError.hidden = false;
  }
});

els.domainName.addEventListener('input', updateAllFQDNPreviews);
els.addDomainBtn.addEventListener('click', () => openDomainDialog(null));
els.addRecordBtn.addEventListener('click', () => {
  els.recordsList.appendChild(createRecordRow());
});
els.domainCloseBtn.addEventListener('click', () => els.domainDialog.close('cancel'));
els.domainCancelBtn.addEventListener('click', () => els.domainDialog.close('cancel'));
els.domainDialog.addEventListener('close', () => {
  els.domainDialog.returnValue = '';
});

// --- Delete Dialog ---
function openDeleteDialog(domain) {
  state.deleteTarget = domain;
  els.deleteBody.textContent = `This will remove "${domain.name}" and its ${(domain.records || []).length} record(s) immediately.`;
  els.deleteDialog.showModal();
}

els.deleteDialog.addEventListener('close', async () => {
  const action = els.deleteDialog.returnValue;
  els.deleteDialog.returnValue = '';
  const target = state.deleteTarget;
  state.deleteTarget = null;
  if (action !== 'delete' || !target) return;

  try {
    await apiFetch(`/api/v1/domains/${encodeURIComponent(target.id)}`, { method: 'DELETE' });
    showBanner(`Deleted ${target.name}.`);
    await Promise.all([loadDomains(els.search.value), refreshHealth()]);
  } catch (err) {
    showBanner(`Delete failed: ${err.message}`, true);
  }
});

// --- Upstream Settings Dialog ---
async function openUpstreamDialog() {
  els.upstreamError.hidden = true;
  els.upstreamError.textContent = '';
  try {
    const s = await apiFetch('/api/v1/settings/upstream');
    els.upstreamEnabled.checked = Boolean(s.enabled);
    els.upstreamAddress.value = s.address || '';
    els.upstreamAddress.required = Boolean(s.enabled);
    els.upstreamDialog.showModal();
  } catch (err) {
    showBanner(`Failed to load upstream settings: ${err.message}`, true);
  }
}

els.upstreamEnabled.addEventListener('change', () => {
  els.upstreamAddress.required = els.upstreamEnabled.checked;
});

els.upstreamForm.addEventListener('submit', async (e) => {
  e.preventDefault();
  els.upstreamError.hidden = true;
  if (els.upstreamEnabled.checked && !els.upstreamAddress.value.trim()) {
    els.upstreamAddress.required = true;
    els.upstreamForm.reportValidity();
    return;
  }

  try {
    await apiFetch('/api/v1/settings/upstream', {
      method: 'PUT',
      body: JSON.stringify({
        enabled: els.upstreamEnabled.checked,
        address: els.upstreamAddress.value.trim(),
      }),
    });
    els.upstreamDialog.close('saved');
    showBanner('Upstream DNS settings saved.');
    await refreshHealth();
  } catch (err) {
    els.upstreamError.textContent = err.message;
    els.upstreamError.hidden = false;
  }
});

els.openUpstreamBtn.addEventListener('click', openUpstreamDialog);
els.upstreamCloseBtn.addEventListener('click', () => els.upstreamDialog.close('cancel'));
els.upstreamCancelBtn.addEventListener('click', () => els.upstreamDialog.close('cancel'));
els.upstreamDialog.addEventListener('close', () => {
  els.upstreamDialog.returnValue = '';
});

// --- Live Lookup ---
async function runLookup() {
  const name = els.lookupName.value.trim();
  const type = els.lookupType.value;
  if (!name) {
    els.lookupForm.reportValidity();
    return;
  }

  try {
    const res = await apiFetch(`/api/v1/lookup?name=${encodeURIComponent(name)}&type=${encodeURIComponent(type)}`);
    els.lookupResult.hidden = false;
    const source = res.forwarded ? 'forwarded' : (res.authoritative ? 'authoritative' : 'local');
    els.lookupBadge.textContent = `${res.rcode} · ${source}`;
    els.lookupBadge.className = res.rcode === 'NOERROR' ? 'badge' : 'badge is-err';

    const port = dnsPortFromAddr(state.health?.dns_addr);
    els.lookupDig.textContent = `dig @127.0.0.1 -p ${port} ${res.query_name} ${res.query_type}`;

    els.lookupAnswers.textContent = '';
    if (!res.answers || res.answers.length === 0) {
      const li = document.createElement('li');
      li.textContent = '(no answer records)';
      els.lookupAnswers.appendChild(li);
    } else {
      for (const a of res.answers) {
        const li = document.createElement('li');
        li.textContent = `${a.name}  ${a.ttl}  IN  ${a.type}  ${a.value}`;
        els.lookupAnswers.appendChild(li);
      }
    }
  } catch (err) {
    els.lookupResult.hidden = false;
    els.lookupBadge.textContent = 'ERROR';
    els.lookupBadge.className = 'badge is-err';
    els.lookupAnswers.textContent = '';
    const li = document.createElement('li');
    li.textContent = err.message;
    els.lookupAnswers.appendChild(li);
  }
}

els.lookupForm.addEventListener('submit', (e) => {
  e.preventDefault();
  runLookup();
});

els.copyDigBtn.addEventListener('click', async () => {
  const cmd = els.lookupDig.textContent;
  if (!cmd) return;
  try {
    await navigator.clipboard.writeText(cmd);
    els.copyDigBtn.textContent = 'Copied!';
    setTimeout(() => { els.copyDigBtn.textContent = 'Copy dig'; }, 1500);
  } catch {
    els.copyDigBtn.textContent = 'Copy failed';
  }
});

// --- Theme toggle (two-state: system default vs literal opposite override) ---
const colorSchemeMeta = document.querySelector('meta[name="color-scheme"]');
const systemDarkQuery = window.matchMedia('(prefers-color-scheme: dark)');

function getStoredColorScheme() {
  try {
    const val = localStorage.getItem('color-scheme');
    return val === 'light' || val === 'dark' ? val : null;
  } catch {
    return null;
  }
}

function getSystemColorScheme() {
  return systemDarkQuery.matches ? 'dark' : 'light';
}

function applyColorScheme(value) {
  colorSchemeMeta.content = value === 'light' || value === 'dark' ? value : 'light dark';
}

els.themeToggleBtn.addEventListener('click', () => {
  const systemScheme = getSystemColorScheme();
  const current = getStoredColorScheme() ?? systemScheme;
  const target = current === 'dark' ? 'light' : 'dark';

  if (target !== systemScheme) {
    try {
      localStorage.setItem('color-scheme', target);
    } catch {}
    applyColorScheme(target);
  } else {
    try {
      localStorage.removeItem('color-scheme');
    } catch {}
    applyColorScheme(null);
  }
});

window.addEventListener('storage', (e) => {
  if (e.key === 'color-scheme') {
    applyColorScheme(e.newValue);
  }
});

// --- Search filter ---
els.search.addEventListener('input', () => {
  clearTimeout(state.searchTimer);
  state.searchTimer = setTimeout(() => {
    loadDomains(els.search.value.trim());
  }, 150);
});

// --- Init ---
refreshHealth();
loadDomains();
