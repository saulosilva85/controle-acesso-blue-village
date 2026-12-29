'use strict';
const $root = document.getElementById('root');
let me = null, page = 'portaria', timer = null, stream = null;

// cria elementos sem usar innerHTML (evita injeção de código)
function h(tag, props, ...kids) {
  const e = document.createElement(tag);
  // nenhum campo mostra sugestões do que já foi digitado
  if (tag === 'input' || tag === 'form' || tag === 'select') e.setAttribute('autocomplete', 'off');
  for (const [k, v] of Object.entries(props || {})) {
    if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
    else if (k in e) e[k] = v;
    else e.setAttribute(k, v);
  }
  e.append(...kids.flat(Infinity).filter(x => x !== null && x !== undefined && x !== false));
  return e;
}
let toastTimer;
function toast(msg, err) {
  const t = document.getElementById('toast');
  t.textContent = msg;
  t.className = 'show' + (err ? ' err' : '');
  // dentro de um <dialog> modal o aviso precisa estar no próprio diálogo para aparecer
  (document.querySelector('dialog[open]') || document.body).append(t);
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => t.className = '', err ? 8000 : 3500);
}
async function api(method, url, body, raw) {
  const r = await fetch('/api/' + url, {
    method, headers: { 'X-BV': '1' },
    body: raw ? body : body ? JSON.stringify(body) : undefined,
  });
  const data = await r.json().catch(() => ({}));
  if (!r.ok) {
    if (r.status === 401 && url !== 'login') { me = null; showLogin(); }
    throw new Error(data.error || 'Erro ' + r.status);
  }
  return data;
}
const run = fn => async ev => {
  if (ev) ev.preventDefault();
  const b = ev && (ev.submitter || ev.currentTarget);
  if (b && b.tagName === 'BUTTON') b.disabled = true;
  try { await fn(ev); } catch (e) { toast(e.message, true); }
  if (b && b.tagName === 'BUTTON') b.disabled = false;
};
const field = (label, name, value, props) => h('div', null, h('label', null, label), h('input', { name, value: value ?? '', ...props }));
// Senha que o gerenciador do navegador não reconhece (senão ele sugere uma "senha forte").
// É um campo de texto mascarado; onde o navegador não mascara, volta a ser campo de senha.
function secretField(label, name, props) {
  const masked = CSS.supports('-webkit-text-security', 'disc');
  const input = h('input', { name, type: masked ? 'text' : 'password', className: masked ? 'masked' : '',
    autocomplete: 'off', spellcheck: false, autocapitalize: 'off', 'data-lpignore': 'true', 'data-1p-ignore': 'true', ...props });
  const toggle = h('button', { type: 'button', className: 'reveal', onclick: () => {
    const hidden = toggle.textContent === 'Mostrar';
    if (masked) input.classList.toggle('masked', !hidden); else input.type = hidden ? 'text' : 'password';
    toggle.textContent = hidden ? 'Ocultar' : 'Mostrar';
  } }, 'Mostrar');
  return h('div', null, h('label', null, label), input, toggle);
}
// caixa "ativo" com o motivo, pedido quando a pessoa desmarca
function activeFields(label, record) {
  const box = check(label, 'active', record.id ? record.active : true);
  const reason = field('Informe o motivo da desativação', 'inactive_reason', record.inactive_reason, { maxLength: 500 });
  const toggle = () => {
    const off = !box.querySelector('input').checked;
    reason.classList.toggle('hidden', !off);
    reason.querySelector('input').required = off;
  };
  box.querySelector('input').addEventListener('change', toggle);
  toggle();
  return [box, reason];
}
// situação com o motivo, a data e quem desativou
const situation = (x, off) => h('div', null, status(x.active, off), !x.active && x.inactive_reason && h('div', { className: 'muted' }, x.inactive_reason),
  !x.active && x.inactive_at && h('div', { className: 'muted' }, new Date(x.inactive_at).toLocaleDateString('pt-BR') + (x.inactive_by ? ' por ' + x.inactive_by : '')));
const select = (label, name, value, options) => h('div', null, h('label', null, label),
  h('select', { name }, options.map(([v, t]) => h('option', { value: v, selected: String(v) === String(value) }, t))));
const check = (label, name, checked) => h('label', null, h('input', { type: 'checkbox', name, checked }), label);
const btn = (text, onclick, cls) => h('button', { type: 'button', className: 'btn ' + (cls || ''), onclick: run(onclick) }, text);
const formData = f => {
  const o = Object.fromEntries(new FormData(f));
  f.querySelectorAll('input[type=checkbox]').forEach(c => o[c.name] = c.checked);
  return o;
};
const table = (cols, rows) => h('div', { className: 'card' }, rows.length
  ? h('table', null, h('tr', null, cols.map(c => h('th', null, c))), rows.map(r => h('tr', null, r.map(c => h('td', null, c)))))
  : h('span', { className: 'muted' }, 'Nenhum registro.'));
const stopCamera = () => { if (stream) stream.getTracks().forEach(t => t.stop()); stream = null; };

// ---------- componentes próprios (substituem as janelas e avisos do navegador) ----------
// confirmação do sistema; devolve true somente se o usuário clicar no botão de confirmar
function confirmBox(title, message, okText) {
  return new Promise(resolve => {
    let ok = false;
    const d = h('dialog', { className: 'confirm' });
    const cancel = h('button', { type: 'button', className: 'btn alt', onclick: () => d.close() }, 'Cancelar');
    d.append(h('h1', null, title), h('p', null, message), h('div', { className: 'actions' }, cancel,
      h('button', { type: 'button', className: 'btn danger', onclick: () => { ok = true; d.close(); } }, okText)));
    d.addEventListener('close', () => { document.body.append(document.getElementById('toast')); d.remove(); resolve(ok); });
    document.body.append(d);
    d.showModal();
    cancel.focus();
  });
}
// valida o formulário e mostra o erro abaixo do campo
function validate(form) {
  form.querySelectorAll('.field-error').forEach(e => e.remove());
  let first = null;
  for (const el of form.querySelectorAll('input,select')) {
    el.removeAttribute('aria-invalid');
    const v = el.validity;
    if (v.valid) continue;
    const msg = v.valueMissing ? 'Preencha este campo.' : v.typeMismatch ? 'Informe um e-mail válido.' :
      v.tooShort ? 'Use pelo menos ' + el.minLength + ' caracteres.' : 'Valor inválido.';
    el.setAttribute('aria-invalid', 'true');
    el.after(h('small', { className: 'field-error', role: 'alert' }, msg));
    el.addEventListener('input', () => { el.removeAttribute('aria-invalid'); if (el.nextSibling?.className === 'field-error') el.nextSibling.remove(); }, { once: true });
    first ||= el;
  }
  if (first) first.focus();
  return !first;
}
// botão "Escolher arquivo" do próprio sistema
function filePicker(text, accept, onchange) {
  const name = h('span', { className: 'muted' }, 'Nenhum arquivo escolhido');
  const input = h('input', { type: 'file', accept, className: 'hidden', onchange: run(async ev => {
    name.textContent = input.files[0] ? input.files[0].name : 'Nenhum arquivo escolhido';
    if (onchange) await onchange(ev);
  }) });
  const root = h('div', { className: 'file' }, h('button', { type: 'button', className: 'btn alt', onclick: () => input.click() }, text), name, input);
  return { root, input };
}

function modal(title, content, onsave) {
  const d = h('dialog', null);
  const close = () => d.close();
  d.append(h('h1', null, title), h('form', { noValidate: true, onsubmit: run(async ev => { if (!validate(ev.target)) return; await onsave(formData(ev.target)); close(); }) },
    content, h('p', null, h('button', { className: 'btn' }, 'Salvar'), h('button', { type: 'button', className: 'btn alt', onclick: close }, 'Cancelar'))));
  d.addEventListener('close', () => { stopCamera(); document.body.append(document.getElementById('toast')); d.remove(); });
  document.body.append(d);
  d.showModal();
}

// Salva um arquivo do servidor na pasta que o usuário escolher ("Salvar como").
async function saveFile(url, name) {
  let handle = null;
  if (window.showSaveFilePicker) {
    const ext = name.slice(name.lastIndexOf('.'));
    const mime = ext === '.zip' ? 'application/zip' : 'application/x-x509-ca-cert';
    try {
      handle = await showSaveFilePicker({ suggestedName: name, types: [{ accept: { [mime]: [ext] } }] });
    } catch (e) {
      if (e.name === 'AbortError') return; // o usuário cancelou
      throw new Error('Não foi possível abrir a janela para salvar: ' + e.message);
    }
  }
  try {
    const r = await fetch(url);
    if (!r.ok) {
      if (r.status === 401) { me = null; showLogin(); }
      throw new Error((await r.json().catch(() => ({}))).error || 'Erro ' + r.status);
    }
    const data = await r.blob();
    if (handle) {
      const out = await handle.createWritable();
      await out.write(data);
      await out.close();
      toast('Arquivo salvo: ' + handle.name);
    } else { // navegador sem "Salvar como": vai para a pasta Downloads
      const a = h('a', { href: URL.createObjectURL(data), download: name });
      a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 60000);
    }
  } catch (e) {
    // não deixa um arquivo vazio que pareça um backup válido
    if (handle && handle.remove && (await handle.getFile().catch(() => null))?.size === 0) await handle.remove().catch(() => {});
    throw e;
  }
}
const stamp = () => { const d = new Date(), p = n => String(n).padStart(2, '0'); return iso(d) + '-' + p(d.getHours()) + p(d.getMinutes()); };

// ---------- telas de entrada ----------
function box(title, fields, label, submit) {
  clearInterval(timer);
  $root.replaceChildren(h('div', { className: 'center' }, h('form', { className: 'box', noValidate: true, onsubmit: run(async ev => { if (validate(ev.target)) await submit(formData(ev.target)); }) },
    h('img', { src: 'logo.png', alt: 'Blue Village Residence' }), h('h1', null, title), fields,
    label && h('p', null, h('button', { className: 'btn' }, label)))));
}
function showLogin() {
  document.querySelectorAll('dialog').forEach(d => d.close());
  box('Controle de Acesso', [field('Usuário', 'username', '', { required: true, autofocus: true }), secretField('Senha', 'password', { required: true })],
    'Entrar', async f => { await api('POST', 'login', f); await start(); });
}
function showSetup() {
  box('Configurar banco de dados', [
    field('Servidor PostgreSQL', 'host', 'localhost'), field('Porta', 'port', '5432'),
    field('Usuário do PostgreSQL', 'user', 'postgres'), secretField('Senha do PostgreSQL', 'password'),
    field('Nome do banco', 'database', 'bluevillage')],
    'Conectar e criar banco', async f => { await api('POST', 'setup', f); toast('Banco configurado. Entre com o usuário admin.'); showLogin(); });
}
async function start() {
  const s = await api('GET', 'status');
  if (!s.configured) {
    if (s.local && !s.has_config) return showSetup();
    return box('Sistema indisponível', h('p', null, s.has_config
      ? 'Sem conexão com o banco de dados. Verifique se o serviço do PostgreSQL está iniciado e recarregue a página.'
      : 'Faça a configuração inicial no próprio servidor, em http://localhost:8080.'));
  }
  try { me = await api('GET', 'me'); } catch { return showLogin(); }
  render();
}

// ---------- layout ----------
const pages = {
  portaria: ['Portaria', pagePortaria], moradores: ['Moradores', pageResidents, 'moradores'], veiculos: ['Veículos', pageVehicles, 'veiculos'],
  acessos: ['Histórico de acessos', pageEvents, 'historico'], funcionarios: ['Funcionários', pageEmployees, 'funcionarios'],
  equipamentos: ['Equipamentos', pageDevices, 'admin'], backup: ['Backup', pageBackup, 'admin'],
  logs: ['Logs', pageLogs, 'admin'],
};
// situação em verde (ativo) ou vermelho
const status = (active, off = 'Inativo') => h('span', { className: active ? 'ok' : 'no' }, active ? 'Ativo' : off);
// o administrador pode tudo; os demais, o que o perfil permitir
const can = p => me.role === 'admin' || me.permissions.includes(p);
let seq = 0;
async function render() {
  clearInterval(timer);
  const current = ++seq;
  try { me = await api('GET', 'me'); } catch (e) { if (me) toast(e.message, true); else return; } // permissões sempre atuais
  if (current !== seq) return;
  const allowed = Object.entries(pages).filter(([, p]) => !p[2] || can(p[2]));
  if (!allowed.some(([k]) => k === page)) page = 'portaria';
  const main = h('main', null, h('h1', null, pages[page][0]));
  if (me.default_password) main.prepend(h('div', { className: 'warn' }, 'O usuário admin ainda usa a senha padrão. ', btn('Alterar agora', passwordModal)));
  $root.replaceChildren(h('div', { className: 'layout' },
    h('nav', null, h('img', { src: 'logo.png', alt: 'Blue Village Residence' }),
      allowed.map(([k, p]) => h('button', { className: k === page ? 'on' : '', onclick: () => { page = k; render(); } }, p[0])),
      h('div', { className: 'who' }, h('div', null, me.name + ' (' + me.role_name + ')'),
        btn('Senha', passwordModal, 'alt'), btn('Sair', async () => { await api('POST', 'logout'); me = null; showLogin(); }, 'alt'))),
    main));
  const body = h('div', null);
  main.append(body);
  try { await pages[page][1](body, () => current === seq); } catch (e) { toast(e.message, true); }
}
// No aplicativo do servidor usa a janela de pastas do Windows.
function chooseFolder(start, chosen) {
  if (!window.bvPickFolder) return folderDialog(start, chosen);
  window.bvFolderChosen = chosen;
  window.bvPickFolder();
}

// Escolha de uma pasta do servidor pelo navegador ou por um computador cliente.
function folderDialog(start, chosen) {
  const d = h('dialog', null);
  const body = h('div', null);
  const show = async path => {
    let list;
    try { list = await api('GET', 'folders?path=' + encodeURIComponent(path)); } catch (e) {
      if (path) return show('');
      throw e;
    }
    const sep = list.path.includes('\\') ? '\\' : '/';
    const join = n => !list.path ? n : list.path.replace(/[\\/]$/, '') + sep + n;
    const name = h('input', { placeholder: 'Nome da nova pasta' });
    body.replaceChildren(...[
      h('p', null, h('code', null, list.path || 'Discos do servidor')),
      h('div', { className: 'folders' },
        list.path ? btn('.. Voltar', () => show(list.parent), 'alt') : null,
        list.folders.map(n => btn(n, () => show(join(n)), 'alt'))),
      list.path ? h('div', { className: 'newfolder' }, name, btn('Criar pasta', async () => show((await api('POST', 'folders', { path: list.path, name: name.value })).path), 'alt')) : null,
      h('p', null,
        list.path ? btn('Usar esta pasta', async () => { d.close(); await chosen(list.path); }) : null,
        btn('Cancelar', () => d.close(), 'alt'))].filter(Boolean));
  };
  d.append(h('h1', null, 'Escolher pasta do backup'), body);
  d.addEventListener('close', () => { document.body.append(document.getElementById('toast')); d.remove(); });
  document.body.append(d);
  d.showModal();
  return show(start);
}

function passwordModal() {
  modal('Alterar minha senha', [secretField('Senha atual', 'current', { required: true }), secretField('Nova senha', 'new', { required: true, minLength: 6 })],
    async f => { await api('POST', 'password', f); me = await api('GET', 'me'); toast('Senha alterada.'); setTimeout(render, 0); });
}

const fmt = s => new Date(s).toLocaleString('pt-BR');
const eventRows = l => l.map(e => [fmt(e.at), e.source, e.credential, h('span', { className: e.allowed ? 'ok' : 'no' }, e.allowed ? 'LIBERADO' : 'NEGADO'), e.description]);
const eventCols = ['Data/hora', 'Origem', 'Tag', 'Situação', 'Veículo / morador'];

// ---------- calendário ----------
const MONTHS = ['Janeiro', 'Fevereiro', 'Março', 'Abril', 'Maio', 'Junho', 'Julho', 'Agosto', 'Setembro', 'Outubro', 'Novembro', 'Dezembro'];
const FIRST_YEAR = 1900, LAST_YEAR = 2100;
const iso = d => d.getFullYear() + '-' + String(d.getMonth() + 1).padStart(2, '0') + '-' + String(d.getDate()).padStart(2, '0');

// seletor de data próprio; onChange recebe 'aaaa-mm-dd' ou '' (todas as datas). Permite de 1900 a 2100.
function datePicker(onChange, initial) {
  let value = initial || '', view = new Date();
  const label = h('span', null), pop = h('div', { className: 'cal hidden', role: 'dialog', 'aria-label': 'Escolher data' });
  const field = h('button', { type: 'button', className: 'date-field', 'aria-expanded': 'false', onclick: () => pop.classList.contains('hidden') ? open() : close() });
  const root = h('div', { className: 'date' }, field, pop);
  field.append(h('span', { className: 'cal-icon' }), label);
  const outside = ev => { if (!root.contains(ev.target)) close(); };
  const escape = ev => { if (ev.key === 'Escape') { close(); field.focus(); } };
  function close() {
    pop.classList.add('hidden'); field.setAttribute('aria-expanded', 'false');
    document.removeEventListener('pointerdown', outside);
    document.removeEventListener('keydown', escape);
  }
  function open() {
    view = value ? new Date(value + 'T00:00') : new Date();
    draw(); pop.classList.remove('hidden'); field.setAttribute('aria-expanded', 'true');
    document.addEventListener('pointerdown', outside);
    document.addEventListener('keydown', escape);
  }
  function update() {
    label.textContent = value ? new Date(value + 'T00:00').toLocaleDateString('pt-BR', { weekday: 'short', day: '2-digit', month: 'long', year: 'numeric' }) : 'Todas as datas';
  }
  const pick = v => { value = v; update(); close(); field.focus(); run(() => onChange(v))(); };
  const button = (text, cls, description, onclick, disabled) => h('button', { type: 'button', className: cls, disabled, onclick, ...(description && { 'aria-label': description }) }, text);
  function draw() {
    const y = view.getFullYear(), m = view.getMonth(), now = new Date(), today = iso(now);
    const move = months => () => { view = new Date(y, m + months, 1); draw(); };
    const month = h('select', { 'aria-label': 'Mês', onchange: ev => { view = new Date(y, Number(ev.target.value), 1); draw(); } },
      MONTHS.map((n, i) => h('option', { value: i, selected: i === m }, n)));
    const year = h('select', { 'aria-label': 'Ano', onchange: ev => { view = new Date(Number(ev.target.value), m, 1); draw(); } },
      Array.from({ length: LAST_YEAR - FIRST_YEAR + 1 }, (_, i) => FIRST_YEAR + i).map(n => h('option', { value: n, selected: n === y }, String(n))));
    const first = new Date(y, m, 1).getDay();
    const days = Array.from({ length: 42 }, (_, i) => {
      const d = new Date(y, m, i - first + 1), v = iso(d);
      const cls = 'day' + (d.getMonth() !== m ? ' other' : '') + (v === today ? ' today' : '') + (v === value ? ' on' : '');
      return button(String(d.getDate()), cls, d.toLocaleDateString('pt-BR'), () => pick(v), d.getFullYear() < FIRST_YEAR || d.getFullYear() > LAST_YEAR);
    });
    pop.replaceChildren(
      h('div', { className: 'cal-head' }, button('‹', 'nav', 'Mês anterior', move(-1), y === FIRST_YEAR && m === 0), month, year,
        button('›', 'nav', 'Próximo mês', move(1), y === LAST_YEAR && m === 11)),
      h('div', { className: 'cal-grid' }, ['Dom', 'Seg', 'Ter', 'Qua', 'Qui', 'Sex', 'Sáb'].map(d => h('b', null, d)), days),
      h('div', { className: 'cal-foot' }, button('Todas as datas', '', '', () => pick('')),
        button('Ontem', '', '', () => pick(iso(new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1)))),
        button('Hoje', '', '', () => pick(today))));
  }
  update();
  return root;
}

// ---------- portaria ----------
const BLOCKS = ['Itacaré', 'Jurerê', 'Gunga'];
let portariaView = 'readings';

function svg(tag, props, ...kids) {
  const e = document.createElementNS('http://www.w3.org/2000/svg', tag);
  for (const [k, v] of Object.entries(props)) e.setAttribute(k, v);
  e.append(...kids);
  return e;
}
// carro visto de lado; a cor vem da classe da vaga
const carIcon = () => svg('svg', { viewBox: '0 0 48 28', 'aria-hidden': 'true' },
  svg('path', { d: 'M4 20v-6l5-2 6-8h15l8 8 7 2v6h-4a5 5 0 0 0-10 0H19a5 5 0 0 0-10 0z' }),
  svg('circle', { cx: 14, cy: 21, r: 4 }), svg('circle', { cx: 36, cy: 21, r: 4 }));

// mapa das vagas: uma por apartamento, térreo (01 a 08) e andares (101 a 708)
function parkingMap(occupied) {
  return h('div', { className: 'blocks' }, BLOCKS.map(name => {
    const taken = new Set(occupied[name] || []);
    const spots = Array.from({ length: 64 }, (_, i) => Math.floor(i / 8) * 100 + i % 8 + 1).map(n => {
      const busy = taken.has(n), label = String(n).padStart(2, '0');
      return h('div', { className: 'spot ' + (busy ? 'busy' : 'free'), title: name + ' ' + label + ': vaga ' + (busy ? 'ocupada' : 'disponível') }, carIcon(), label);
    });
    return h('div', { className: 'card' }, h('h2', null, 'Bloco ' + name),
      h('p', null, h('span', { className: 'ok' }, (64 - taken.size) + (taken.size === 63 ? ' disponível' : ' disponíveis')), ' · ', h('span', { className: 'no' }, taken.size + (taken.size === 1 ? ' ocupada' : ' ocupadas'))),
      h('div', { className: 'spots' }, spots));
  }));
}

// foto do morador vinculado ao veículo lido; guardada só enquanto a Portaria está aberta
function residentPhoto(id, photos) {
  const img = h('img', { className: 'thumb', alt: '' });
  if (!id || !can('moradores')) return h('span', { className: 'thumb none' }, 'sem foto');
  // vale por 1 minuto: foto trocada ou removida logo deixa de aparecer
  if (!(Date.now() - photos.get(id)?.at < 60000)) photos.set(id, { at: Date.now(), photo: api('GET', 'residents/' + id + '/photo').then(r => r.photo, () => { photos.delete(id); return ''; }) });
  const box = h('span', { className: 'thumb none' }, 'sem foto');
  photos.get(id).photo.then(p => { if (p) { img.src = 'data:image/jpeg;base64,' + p; box.replaceWith(img); } });
  return box;
}

// rolagem automática: desce devagar, volta ao topo e pula para o topo quando chega leitura nova.
// Para enquanto o mouse ou o dedo estiver sobre a lista.
function autoScroll(box, alive) {
  let hold = false, wait = 100, position = 0;
  box.addEventListener('pointerenter', () => hold = true);
  box.addEventListener('pointerleave', () => { hold = false; position = box.scrollTop; wait = 50; });
  const tick = setInterval(() => {
    if (!alive()) return clearInterval(tick);
    if (hold) return;
    if (wait > 0) {
      if (--wait === 0 && position >= box.scrollHeight - box.clientHeight - 1) { position = box.scrollTop = 0; wait = 100; }
      return;
    }
    position += 1;
    box.scrollTop = position;
    if (position >= box.scrollHeight - box.clientHeight) wait = 75;
  }, 40);
  return () => { position = box.scrollTop = 0; wait = 150; };
}

async function pagePortaria(el, alive) {
  const top = h('div', null), feed = h('div', { className: 'feed' }), photos = new Map();
  const readings = h('div', null, h('h2', null, 'Últimas leituras das antenas'), feed), map = h('div', null), tabs = h('div', { className: 'bar' });
  el.append(top, tabs, readings, map);
  const toTop = autoScroll(feed, alive);
  let shown = null, drawn = null;
  const show = view => {
    portariaView = can('moradores') ? view : 'readings';
    readings.classList.toggle('hidden', portariaView !== 'readings');
    map.classList.toggle('hidden', portariaView !== 'map');
    if (can('moradores')) tabs.replaceChildren(...[['readings', 'Últimas leituras'], ['map', 'Mapa de vagas']]
      .map(([k, t]) => btn(t, () => show(k), k === portariaView ? '' : 'alt')));
  };
  show(portariaView);
  const load = async () => {
    const [s, ev] = await Promise.all([api('GET', 'summary'), api('GET', 'events')]);
    if (!alive()) return;
    top.replaceChildren(
      h('div', { className: 'cards' }, [['Moradores ativos', s.residents], ['Veículos ativos', s.vehicles], ['Leituras hoje', s.today], ['Negados hoje', s.denied],
        ['Total de vagas', s.spots], ['Vagas disponíveis', s.free], ['Vagas ocupadas', s.occupied]]
        .map(([t, v]) => h('div', { className: 'card' }, t, h('b', null, String(v))))),
      !s.parking_ready && me.role === 'admin' ? h('div', { className: 'warn' }, 'Para contar as vagas, cadastre em Equipamentos uma antena de entrada e uma de saída e informe o sentido de cada uma.') : '',
      s.unknown.length ? h('div', { className: 'warn' }, h('b', null, 'Tags lidas sem cadastro: '),
        s.unknown.map(u => {
          const text = u.tag.replace(/^[CU]:/, '') + ' (' + u.source + ')';
          return can('veiculos_editar') ? btn(text, () => vehicleModal(/^[CU]:/.test(u.tag) ? { antenna_code: u.tag } : { tag: u.tag }), 'alt') : h('span', null, ' ' + text + ' ');
        })) : '');
    if (s.map && JSON.stringify(s.map) !== drawn) {
      drawn = JSON.stringify(s.map);
      map.replaceChildren(s.unrecognized.length ? h('div', { className: 'warn' }, 'Fora do mapa (corrija o bloco ou o apartamento no cadastro do morador): ' + s.unrecognized.slice(0, 15).join(', ')) : '',
        parkingMap(s.map));
    }
    // só redesenha quando chega leitura nova, para não interromper a rolagem
    const last = ev.slice(0, 20), key = last.map(e => e.id).join();
    if (key === shown) return;
    shown = key;
    feed.replaceChildren(table(['Foto', ...eventCols], eventRows(last).map((r, i) => [residentPhoto(last[i].resident_id, photos), ...r])));
    toTop();
  };
  await load();
  if (alive()) timer = setInterval(() => load().catch(() => {}), 3000);
}
async function pageEvents(el) {
  const list = h('div', null);
  const load = async date => list.replaceChildren(table(eventCols, eventRows(await api('GET', 'events?date=' + date))));
  el.append(h('div', { className: 'bar' }, datePicker(load), h('span', { className: 'muted' }, 'Mostra até 500 registros.')), list);
  await load('');
}

async function pageLogs(el) {
  const list = h('div', null);
  const load = async date => {
    const rows = await api('GET', 'logs?date=' + date);
    list.replaceChildren(table(['Data e hora', 'Usuário', 'Ação', 'Detalhes'],
      rows.map(l => [new Date(l.at).toLocaleString('pt-BR'), l.username, l.action, l.detail])));
  };
  const today = iso(new Date());
  let date = today;
  el.append(h('div', { className: 'bar' }, datePicker(d => load(date = d), today), btn('Atualizar', () => load(date), 'alt'),
    h('span', { className: 'muted' }, 'Mostra até 2000 registros.')), list);
  await load(date);
}

function searchList(el, placeholder, newLabel, onNew, load) {
  const list = h('div', null);
  let t, n = 0;
  const refresh = async q => {
    const mine = ++n, content = await load(q);
    if (mine === n) list.replaceChildren(content);
  };
  const input = h('input', { placeholder, oninput: () => { clearTimeout(t); t = setTimeout(() => refresh(input.value).catch(e => toast(e.message, true)), 250); } });
  el.append(h('div', { className: 'bar' }, input, newLabel && btn(newLabel, onNew)), list);
  return refresh('');
}

// ---------- moradores ----------
async function pageResidents(el) {
  await searchList(el, 'Buscar por nome, CPF, bloco ou apartamento', can('moradores_editar') && 'Novo morador', () => residentModal({}), async q => {
    const l = await api('GET', 'residents?q=' + encodeURIComponent(q));
    return table(['Nome', 'Bloco', 'Apto/Casa', 'Telefone', 'Veículos', 'Acesso', 'Facial', 'Situação', ''], l.map(r => [
      r.name, r.block, r.apartment, r.phone, String(r.vehicles),
      r.blocked_names ? h('span', { className: 'no' }, 'Bloqueado: ' + r.blocked_names) : 'Todos',
      facialStatus(r),
      situation(r),
      h('div', null, can('moradores_editar') && btn('Editar', () => residentModal(r), 'alt'), can('veiculos_editar') && btn('Veículo', () => vehicleModal({ resident_id: r.id }), 'alt'),
        me.role === 'admin' && btn('Excluir', async () => {
          if (!await confirmBox('Excluir morador', 'Excluir ' + r.name + ' e os veículos vinculados? O cadastro sai do sistema e não pode ser recuperado. A foto e as tags continuam gravadas nos aparelhos, sem acesso.', 'Excluir')) return;
          try { await api('DELETE', 'residents/' + r.id); toast('Morador excluído.'); } finally { render(); }
        }, 'danger'))]));
  });
}

// reduz a imagem para no máximo 600 px e 95 KB (limite comum dos leitores faciais)
function toJPEG(source, width, height) {
  const scale = Math.min(1, 600 / Math.max(width, height));
  const c = document.createElement('canvas');
  c.width = Math.round(width * scale); c.height = Math.round(height * scale);
  c.getContext('2d').drawImage(source, 0, 0, c.width, c.height);
  let q = 0.92, url = c.toDataURL('image/jpeg', q);
  while (url.length > 126000 && q > 0.3) url = c.toDataURL('image/jpeg', q -= 0.08);
  return url.split(',')[1];
}

// foto facial, consentimento e locais liberados (moradores e funcionários)
async function facialFields(r, base, who) {
  let photo = r.has_photo ? 'keep' : '';
  const img = h('img', { className: 'photo', alt: 'Foto facial' });
  const show = b64 => b64 ? img.src = 'data:image/jpeg;base64,' + b64 : img.removeAttribute('src');
  if (r.has_photo) show((await api('GET', base + '/' + r.id + '/photo')).photo);
  const video = h('video', { className: 'hidden', autoplay: true, muted: true, playsInline: true });
  const snap = btn('Capturar', () => {
    if (!video.videoWidth) return;
    photo = toJPEG(video, video.videoWidth, video.videoHeight); show(photo);
    stopCamera(); video.classList.add('hidden'); snap.classList.add('hidden');
  }, 'hidden');
  const camera = btn('Usar webcam', async () => {
    if (!navigator.mediaDevices) throw new Error('A webcam precisa de conexão segura: abra o sistema por https://IP-DO-SERVIDOR:8443 e instale o certificado neste computador.');
    stopCamera();
    stream = await navigator.mediaDevices.getUserMedia({ video: { width: 640, height: 480 } });
    video.srcObject = stream; video.classList.remove('hidden'); snap.classList.remove('hidden');
  }, 'alt');
  const file = filePicker('Enviar foto', 'image/*', async ev => {
    const f = ev.target.files[0];
    if (!f) return;
    const bmp = await createImageBitmap(f);
    photo = toJPEG(bmp, bmp.width, bmp.height); show(photo);
  });
  const points = await api('GET', 'access-points');
  const access = points.map(p => check(p.name, 'allow_' + p.id, !(r.blocked || []).includes(p.id)));
  return {
    nodes: [h('h2', null, 'Reconhecimento facial'), img, h('div', null, camera, snap,
      btn('Remover foto', () => { photo = ''; show(''); }, 'alt')), video, file.root,
      check('O ' + who + ' autorizou o uso da foto facial para controle de acesso (LGPD)', 'consent', r.consent),
      h('h2', null, 'Locais liberados (reconhecimento facial)'),
      points.length ? [h('p', { className: 'muted' }, 'Desmarque os locais em que esta pessoa NÃO pode entrar. Ex.: academia para crianças.'), access]
        : h('p', { className: 'muted' }, 'Nenhum leitor facial cadastrado em Equipamentos.')],
    values: f => ({ photo, blocked: points.filter(p => !f['allow_' + p.id]).map(p => p.id) }),
  };
}

// situação do envio da foto aos leitores
const facialStatus = r => !r.has_photo ? h('span', { className: 'muted' }, 'sem foto') : r.sync_error ? h('div', { className: 'no' }, 'erro no leitor', h('div', { className: 'muted' }, r.sync_error)) :
  h('span', { className: 'ok' }, r.synced ? 'sincronizado' : 'foto salva');

async function residentModal(r) {
  const facial = await facialFields(r, 'residents', 'morador (ou responsável)');
  modal(r.id ? 'Editar morador' : 'Novo morador', [
    h('div', { className: 'grid' },
      field('Nome completo', 'name', r.name, { required: true }), field('CPF', 'cpf', r.cpf), field('RG', 'rg', r.rg),
      field('Telefone', 'phone', r.phone), field('E-mail', 'email', r.email, { type: 'email' }), select('Bloco', 'block', r.block || '', [['', 'Selecione...'], ...[...BLOCKS, ...(r.block && !BLOCKS.includes(r.block) ? [r.block] : [])].map(b => [b, b])]),
      field('Apartamento', 'apartment', r.apartment, { required: true, placeholder: '01 a 08 ou 101 a 708' }),
      select('Vínculo', 'kind', r.kind, [['proprietario', 'Proprietário'], ['inquilino', 'Inquilino'], ['dependente', 'Dependente']])),
    field('Observações', 'notes', r.notes),
    facial.nodes,
    activeFields('Cadastro ativo (desmarque para bloquear o acesso)', r),
  ], async f => {
    const res = await api(r.id ? 'PUT' : 'POST', 'residents' + (r.id ? '/' + r.id : ''), { ...f, ...facial.values(f) });
    if (res.warnings.length) toast('Salvo, mas houve falha no leitor facial: ' + res.warnings.join('; '), true);
    else toast('Morador salvo.');
    setTimeout(render, 0);
  });
}

// ---------- veículos ----------
const vehicleKinds = [['', 'Carro'], ['moto', 'Moto']];
async function pageVehicles(el) {
  await searchList(el, 'Buscar por placa, tag, modelo ou morador', can('veiculos_editar') && 'Novo veículo', () => vehicleModal({}), async q => {
    const l = await api('GET', 'vehicles?q=' + encodeURIComponent(q));
    return table(['Placa', 'Tipo', 'Modelo', 'Cor', 'Tag', 'Morador', 'Bloco/Apto', 'Situação', ''], l.map(v => [
      v.plate, v.kind ? 'Moto' : 'Carro', v.model, v.color, h('div', null, v.tag, v.sync_error && h('div', { className: 'no' }, 'erro na antena', h('div', { className: 'muted' }, v.sync_error))), v.resident, v.block + ' / ' + v.apartment,
      situation(v, 'Bloqueado'),
      h('div', null, can('veiculos_editar') && btn('Editar', () => vehicleModal(v), 'alt'), me.role === 'admin' && btn('Excluir', async () => {
        if (!await confirmBox('Excluir veículo', 'Excluir o veículo de placa ' + v.plate + '? A tag continua gravada na antena, sem acesso.', 'Excluir')) return;
        try { await api('DELETE', 'vehicles/' + v.id); } finally { render(); }
      }, 'danger'))]));
  });
}
async function vehicleModal(v) {
  const [residents, summary] = await Promise.all([api('GET', 'residents'), api('GET', 'summary')]);
  const reads = summary.unknown.filter(u => /^[CU]:/.test(u.tag)).map(u => [u.tag, u.source + ' às ' + new Date(u.at).toLocaleTimeString('pt-BR') + ' (' + u.tag.slice(2) + ')']);
  if (v.antenna_code && !reads.some(r => r[0] === v.antenna_code)) reads.unshift([v.antenna_code, 'Código atual (' + v.antenna_code.slice(2) + ')']);
  const sel = select('Morador', 'resident_id', v.resident_id, [['', 'Selecione...'],
    ...residents.map(r => [r.id, r.name + ' - ' + (r.block ? 'Bl ' + r.block + ' ' : '') + 'Ap ' + r.apartment])]);
  const filter = h('input', { placeholder: 'Digite para filtrar os moradores', oninput: ev => {
    const q = ev.target.value.toLowerCase();
    for (const o of sel.querySelectorAll('option')) o.hidden = o.value !== '' && !o.textContent.toLowerCase().includes(q);
  } });
  modal(v.id ? 'Editar veículo' : 'Novo veículo', [filter, sel,
    h('div', { className: 'grid' },
      field('Placa', 'plate', v.plate, { required: true, maxLength: 8, placeholder: 'ABC1D23' }),
      select('Tipo de veículo', 'kind', v.kind ? 'moto' : '', vehicleKinds),
      field('Modelo do veículo', 'model', v.model, { required: true }), field('Cor', 'color', v.color),
      field('Número da tag', 'tag', v.tag, { required: true, placeholder: 'Número no verso da tag' })),
    select('Leitura feita pela antena (recomendado)', 'antenna_code', v.antenna_code, [['', 'Calcular pelo número da tag'], ...reads]),
    h('p', { className: 'muted' }, 'Se o carro não for reconhecido: aproxime-o da antena, reabra este cadastro e escolha a leitura que aparecer na lista.'),
    activeFields('Veículo liberado (desmarque para bloquear o acesso)', v),
  ], async f => {
    const res = await api(v.id ? 'PUT' : 'POST', 'vehicles' + (v.id ? '/' + v.id : ''), { ...f, resident_id: Number(f.resident_id) });
    if (res.warnings.length) toast('Salvo, mas houve falha na antena: ' + res.warnings.join('; '), true);
    else toast('Veículo salvo.');
    setTimeout(render, 0);
  });
}

// ---------- funcionários ----------
async function pageEmployees(el) {
  const [l, { profiles, permissions }] = await Promise.all([api('GET', 'employees'), api('GET', 'profiles')]);
  const admin = me.role === 'admin';
  const roles = profiles.filter(p => p.assignable).map(p => [p.key, p.name]);
  const profileName = key => (profiles.find(p => p.key === key) || { name: key }).name;
  const edit = async e => {
  const facial = await facialFields(e, 'employees', 'funcionário');
  modal(e.id ? 'Editar funcionário' : 'Novo funcionário', [
    h('div', { className: 'grid' }, field('Nome', 'name', e.name, { required: true }), field('CPF', 'cpf', e.cpf), field('Telefone', 'phone', e.phone),
      field('Usuário de acesso', 'username', e.username, { required: true }),
      secretField(e.id ? 'Nova senha (deixe vazio para manter)' : 'Senha', 'password', { required: !e.id }),
      select('Perfil', 'role', e.role || 'porteiro', roles)),
    facial.nodes,
    activeFields('Cadastro ativo (desmarque para bloquear o acesso ao sistema e ao condomínio)', e),
  ], async f => {
    const res = await api(e.id ? 'PUT' : 'POST', 'employees' + (e.id ? '/' + e.id : ''), { ...f, ...facial.values(f) });
    if (res.warnings.length) toast('Salvo, mas houve falha no leitor facial: ' + res.warnings.join('; '), true);
    else toast('Funcionário salvo.');
    setTimeout(render, 0);
  });
  };
  el.append(h('div', { className: 'bar' }, roles.length > 0 && btn('Novo funcionário', () => edit({}))),
    table(['Nome', 'Usuário', 'Perfil', 'Telefone', 'Facial', 'Situação', ''], l.map(e => [e.name, e.username, profileName(e.role), e.phone, facialStatus(e), situation(e),
      h('div', null, roles.some(r => r[0] === e.role) && btn('Editar', () => edit(e), 'alt'),
        admin && e.id !== me.id && e.username !== 'admin' && btn('Excluir', async () => {
          if (!await confirmBox('Excluir funcionário', 'Excluir ' + e.name + ' (usuário ' + e.username + ')? Ele perderá o acesso ao sistema. A foto continua gravada nos leitores faciais, sem acesso.', 'Excluir')) return;
          await api('DELETE', 'employees/' + e.id); toast('Funcionário excluído.'); render();
        }, 'danger'))])));
  if (!admin) return;

  const editProfile = p => modal(p.key ? 'Editar perfil' : 'Novo perfil', [
    // o nome dos perfis padrão é só texto: não há campo para clicar
    p.builtin ? h('div', null, h('label', null, 'Nome do perfil'), h('p', null, h('b', null, p.name)))
      : field('Nome do perfil', 'name', p.name, { required: true, maxLength: 40 }),
    h('p', { className: 'muted' }, 'Marque o que este perfil pode fazer. A tela da Portaria é liberada para todos. Excluir, Equipamentos, Backup e Logs são exclusivos do Administrador. Quem cadastra funcionários só alcança os perfis com menos permissões que o seu: se marcar aqui algo que o Supervisor não tem, ele deixa de cadastrar este perfil.'),
    permissions.map(x => check(x.label, 'perm_' + x.key, (p.permissions || []).includes(x.key))),
  ], async f => {
    await api(p.key ? 'PUT' : 'POST', 'profiles' + (p.key ? '/' + p.key : ''), { name: f.name, permissions: permissions.filter(x => f['perm_' + x.key]).map(x => x.key) });
    toast('Perfil salvo.'); setTimeout(render, 0);
  });
  el.append(h('h2', null, 'Perfis de acesso'), h('div', { className: 'bar' }, btn('Novo perfil', () => editProfile({}))),
    table(['Perfil', 'Pode fazer', ''], profiles.map(p => [p.name,
      p.key === 'admin' ? 'Acesso total ao sistema' : permissions.filter(x => p.permissions.includes(x.key)).map(x => x.label).join(', ') || 'Somente a portaria',
      h('div', null, p.key !== 'admin' && btn('Editar', () => editProfile(p), 'alt'),
        !p.builtin && btn('Excluir', async () => {
          if (!await confirmBox('Excluir perfil', 'Excluir o perfil ' + p.name + '?', 'Excluir')) return;
          await api('DELETE', 'profiles/' + p.key); toast('Perfil excluído.'); render();
        }, 'danger'))])));
}

// ---------- equipamentos ----------
const deviceTypes = [['intelbras', 'Facial Intelbras (Bio-T)'], ['controlid', 'Facial Control iD'], ['hikvision', 'Facial Hikvision'], ['controlid_uhf', 'Antena Control iD iDUHF / iDUHF Lite'], ['antena', 'Antena genérica de tag (TCP)']];
async function pageDevices(el) {
  const l = await api('GET', 'devices');
  const admin = me.role === 'admin';
  const edit = d => modal(d.id ? 'Editar equipamento' : 'Novo equipamento', [
    h('div', { className: 'grid' }, field('Nome (ex.: Portaria entrada)', 'name', d.name, { required: true }), select('Tipo', 'type', d.type, deviceTypes),
      field('Endereço IP (antena: IP:porta)', 'host', d.host, { required: true }), field('Usuário do equipamento', 'username', d.username, { autocomplete: 'off' }),
      secretField(d.id ? 'Senha (vazio = manter)' : 'Senha do equipamento', 'password'),
      select('Antena de entrada ou saída? (conta as vagas)', 'direction', d.direction || '', [['', 'Não se aplica'], ['entrada', 'Entrada'], ['saida', 'Saída']])),
    check('Ativo', 'active', d.id ? d.active : true),
  ], async f => { await api(d.id ? 'PUT' : 'POST', 'devices' + (d.id ? '/' + d.id : ''), f); toast('Equipamento salvo.'); setTimeout(render, 0); });
  el.append(h('div', { className: 'bar' }, admin && btn('Novo equipamento', () => edit({})),
    btn('Exportar fotos e planilha (outros leitores)', () => saveFile('/api/export/faces', 'faces-bluevillage.zip'), 'alt')),
    table(['Nome', 'Tipo', 'Endereço', 'Situação', ''], l.map(d => [d.name, (deviceTypes.find(t => t[0] === d.type) || [0, d.type])[1], d.host, status(d.active),
      h('div', null,
        btn('Testar', async () => { await api('POST', 'devices/' + d.id + '/test'); toast('Comunicação OK.'); }, 'alt'),
        d.type !== 'antena' && btn(d.type === 'controlid_uhf' ? 'Sincronizar veículos' : 'Sincronizar moradores', async () => {
          const r = await api('POST', 'devices/' + d.id + '/sync'); toast(r.ok + ' enviados, ' + r.failed + ' com falha.', r.failed > 0);
        }, 'alt'),
        admin && btn('Editar', () => edit(d), 'alt'),
        admin && btn('Excluir', async () => {
          if (!await confirmBox('Excluir equipamento', 'Excluir ' + d.name + '? As pessoas e tags já gravadas no aparelho NÃO são apagadas e continuam com acesso. Para retirá-las, desative os cadastros antes.', 'Excluir')) return;
          await api('DELETE', 'devices/' + d.id); render();
        }, 'danger'))])));
  if (admin) {
    const { ips, code } = await api('GET', 'network');
    el.append(h('div', { className: 'card' }, h('h2', null, 'Acesso por outros computadores'),
      ips.length ? [h('p', null, 'No outro computador, execute o instalador, escolha "Computador Cliente" e informe o IP deste servidor:'),
        ips.map(ip => h('p', null, h('code', null, ip))),
        h('p', null, 'Código de conferência: ', h('code', null, code)),
        h('p', { className: 'muted' }, 'Pelo navegador (opcional): instale o certificado e acesse https://IP:8443.'),
        btn('Baixar certificado', () => saveFile('/certificado', 'certificado-bluevillage.crt'), 'alt')]
        : h('p', { className: 'muted' }, 'Acesso pela rede indisponível. Verifique a conexão do servidor e o arquivo de log.')));
    const { token } = await api('GET', 'integration');
    el.append(h('div', { className: 'card' }, h('h2', null, 'Integração com controladoras e outros sistemas'),
      h('p', null, 'Envie POST para ', h('code', null, location.origin + '/api/integracao/acesso'), ' com o cabeçalho ', h('code', null, 'Authorization: Bearer ' + token),
        ' e o corpo ', h('code', null, '{"tag":"123456","origem":"Portaria"}'), '. A resposta informa se o acesso está liberado.')));
  }
}

// ---------- backup ----------
async function pageBackup(el) {
  const plan = await api('GET', 'backup/schedule');
  el.append(h('div', { className: 'card' }, h('h2', null, 'Fazer backup'),
    h('p', null, 'Gera um arquivo .zip com todos os dados e fotos. Guarde-o em local seguro, fora deste servidor. Use para guardar uma cópia quando quiser.'),
    btn('Baixar backup agora', () => saveFile('/api/backup', 'backup-bluevillage-' + stamp() + '.zip'))));
  let folder = plan.folder;
  const [hour, minute] = (plan.time || '23:00').split(':');
  const list = (count, chosen) => h('select', null, Array.from({ length: count }, (_, i) => {
    const v = String(i).padStart(2, '0');
    return h('option', { value: v, selected: v === chosen }, v);
  }));
  const hours = list(24, hour), minutes = list(60, minute);
  const where = h('code', null, folder || 'nenhuma pasta escolhida');
  el.append(h('div', { className: 'card' }, h('h2', null, 'Backup automático agendado'),
    h('p', null, 'O servidor grava um backup todos os dias no horário informado. São mantidos os 30 mais recentes.'),
    h('p', null, 'Situação: ', plan.folder ? 'ativado, todos os dias às ' + plan.time + '.' : 'desativado.',
      plan.last ? ' Último backup: ' + plan.last + '.' : ''),
    plan.error ? h('p', { className: 'warn-text' }, 'A última tentativa falhou: ' + plan.error) : null,
    h('label', null, 'Horário (hora e minuto)'), h('div', { className: 'clock' }, hours, ':', minutes),
    h('label', null, 'Pasta no servidor'), h('p', null, where),
    btn('Escolher pasta', () => chooseFolder(folder || '', path => { folder = path; where.textContent = path; }), 'alt'),
    h('p', null,
      btn('Salvar agendamento', async () => {
        if (!folder) throw new Error('Escolha a pasta do backup.');
        await api('PUT', 'backup/schedule', { folder, time: hours.value + ':' + minutes.value });
        toast('Backup agendado.'); render();
      }),
      plan.folder ? btn('Desativar', async () => { await api('PUT', 'backup/schedule', { folder: '', time: '' }); toast('Backup automático desativado.'); render(); }, 'alt') : null)));
  if (me.role !== 'admin') return;
  const file = filePicker('Escolher arquivo', '.zip');
  el.append(h('div', { className: 'card' }, h('h2', null, 'Restaurar backup'),
    h('p', { className: 'no' }, 'Atenção: todos os dados atuais serão substituídos pelos do arquivo.'), file.root,
    btn('Restaurar', async () => {
      const backup = file.input.files[0];
      if (!backup) throw new Error('Escolha o arquivo de backup.');
      if (!await confirmBox('Restaurar backup', 'Os dados atuais serão substituídos pelos do arquivo ' + backup.name + '.', 'Restaurar')) return;
      const res = await api('POST', 'backup/restore', backup, true);
      me = null; showLogin();
      if (res.warnings.length) toast('Backup restaurado, mas atenção: ' + res.warnings.join('; '), true);
      else toast('Backup restaurado. Entre novamente; os aparelhos serão atualizados automaticamente.');
    }, 'danger')));
}

start().catch(e => toast(e.message, true));
