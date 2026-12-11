// 手机审批页：票据即身份。
//
// 页面只做两件事：轮询 /m/a/<ticket>/state 显示这条审批，和在用户点了
// 「批准/拒绝」之后开一条短 WS 发送 approval.resolve。打开链接本身不发
// 任何写命令——IM 的链接预览机器人抓页面不会误批。

const T = {
  clientHello: 'client.hello',
  approvalResolve: 'approval.resolve',
};

const params = new URLSearchParams(location.search);
const pathMatch = location.pathname.match(/\/m\/a\/([^/]+)/);
const ticket = pathMatch ? pathMatch[1] : params.get('ticket') || '';

const els = {
  state: document.getElementById('state'),
  card: document.getElementById('card'),
  tool: document.getElementById('tool'),
  prompt: document.getElementById('prompt'),
  body: document.getElementById('body'),
  note: document.getElementById('note'),
  actions: document.getElementById('actions'),
  done: document.getElementById('done'),
  doneText: document.getElementById('doneText'),
  error: document.getElementById('error'),
  errorText: document.getElementById('errorText'),
  allow: document.getElementById('allow'),
  deny: document.getElementById('deny'),
};

let state = null;
let timer = null;
let sending = false;

function setChip(text, cls) {
  els.state.textContent = text;
  els.state.className = 'chip' + (cls ? ' ' + cls : '');
}

function showError(text) {
  els.card.hidden = true;
  els.actions.hidden = true;
  els.error.hidden = false;
  els.errorText.textContent = text;
  setChip('不可用', 'err');
}

function esc(s) {
  return String(s ?? '');
}

function renderBody(payload) {
  const kind = payload.kind || '';
  const lines = [];
  if (kind === 'command') {
    if (payload.shell) {
      lines.push('shell: ' + payload.shell);
    } else if (Array.isArray(payload.command) && payload.command.length) {
      lines.push('argv: ' + payload.command.join(' '));
    }
    if (payload.cwd) lines.push('cwd: ' + payload.cwd);
    if (payload.backend) lines.push('backend: ' + payload.backend);
    if (payload.timeout_ms) lines.push('timeout: ' + payload.timeout_ms + 'ms');
  } else if (kind === 'external') {
    if (payload.tool) lines.push('tool: ' + payload.tool);
    if (payload.source) lines.push('source: ' + payload.source);
    const args = payload.args;
    if (args && typeof args === 'object' && Object.keys(args).length) {
      lines.push('args: ' + JSON.stringify(args, null, 2));
    }
  } else {
    if (payload.path) lines.push('path: ' + payload.path);
    if (payload.truncated) lines.push('（diff 已截断）');
  }

  els.body.replaceChildren();
  if (payload.diff) {
    const pre = document.createElement('div');
    for (const raw of payload.diff.split('\n')) {
      const span = document.createElement('div');
      span.textContent = raw;
      if (raw.startsWith('@@')) span.className = 'hunk';
      else if (raw.startsWith('+') && !raw.startsWith('+++')) span.className = 'add';
      else if (raw.startsWith('-') && !raw.startsWith('---')) span.className = 'del';
      pre.appendChild(span);
    }
    els.body.appendChild(pre);
  } else {
    els.body.textContent = lines.join('\n');
  }
  els.tool.textContent = payload.tool || payload.kind || '—';
}

function render(s) {
  state = s;
  if (s.status === 'pending') {
    setChip('等待审批', 'pending');
    if (!s.payload) {
      showError('这条审批已经不在待办里（可能已由其他端处理）。');
      return;
    }
    els.error.hidden = true;
    els.card.hidden = false;
    els.actions.hidden = false;
    els.done.hidden = true;
    els.tool.textContent = s.payload.tool || s.payload.kind || '—';
    els.prompt.textContent = '';
    renderBody(s.payload);
    if (s.payload.reason) {
      els.note.hidden = false;
      els.note.textContent = s.payload.reason;
    } else {
      els.note.hidden = true;
    }
    return;
  }

  els.actions.hidden = true;
  els.card.hidden = true;
  if (s.status === 'resolved') {
    const label = s.decision === 'deny' ? '已拒绝' : s.decision === 'expired' ? '已过期' : '已批准';
    setChip(label, s.decision === 'deny' ? 'err' : 'ok');
    els.done.hidden = false;
    els.doneText.textContent = label + (s.note ? '：' + s.note : '') + '（此页面可以关掉了）';
  } else {
    setChip('票据已过期', 'err');
    els.done.hidden = false;
    els.doneText.textContent = '审批链接已过期，请在桌面端处理。';
  }
}

async function poll() {
  try {
    const res = await fetch(location.pathname.replace(/\/$/, '') + '/state', {
      headers: { Accept: 'application/json' },
      cache: 'no-store',
    });
    if (res.status === 404) {
      showError('审批链接无效或已过期。');
      stopPolling();
      return;
    }
    if (!res.ok) throw new Error('HTTP ' + res.status);
    const body = await res.json();
    render(body);
    if (body.status !== 'pending') stopPolling();
  } catch (err) {
    // 网络抖动不改变票面状态，下一轮再试。
    setChip('重试中…', 'pending');
  }
}

function stopPolling() {
  if (timer) clearInterval(timer);
  timer = null;
}

function decide(decision) {
  if (sending || !state) return;
  sending = true;
  els.allow.disabled = true;
  els.deny.disabled = true;
  setChip('提交中…', 'pending');

  const scheme = location.protocol === 'https:' ? 'wss' : 'ws';
  const url = scheme + '://' + location.host + '/ws?ticket=' + encodeURIComponent(ticket);
  const ws = new WebSocket(url);
  let settled = false;

  const finish = (message, ok) => {
    if (settled) return;
    settled = true;
    try { ws.close(); } catch {}
    sending = false;
    els.allow.disabled = false;
    els.deny.disabled = false;
    if (ok) {
      setChip(message, 'ok');
      els.actions.hidden = true;
      els.done.hidden = false;
      els.doneText.textContent = message + '（此页面可以关掉了）';
      stopPolling();
    } else {
      setChip('失败', 'err');
      showError(message);
    }
  };

  ws.onopen = () => {
    ws.send(JSON.stringify({
      version: 1,
      type: T.clientHello,
      payload: { client_version: 'jiaoag-mobile', protocol_version: 1 },
    }));
    ws.send(JSON.stringify({
      version: 1,
      type: T.approvalResolve,
      payload: {
        session_id: state.session_id,
        approval_id: state.approval_id,
        decision,
      },
    }));
  };
  ws.onmessage = (ev) => {
    let env;
    try { env = JSON.parse(ev.data); } catch { return; }
    if (env.type === 'error') {
      finish((env.payload && env.payload.message) || '服务端拒绝了这次裁决', false);
    }
  };
  ws.onclose = () => {
    if (!settled) finish(decision === 'deny' ? '已拒绝' : '已批准', true);
  };
  ws.onerror = () => finish('连接失败，请稍后再试', false);

  // WS 上没有回执帧，服务端落定后由下一次轮询确认；这里给一个兜底超时。
  setTimeout(() => {
    if (!settled) {
      settled = true;
      try { ws.close(); } catch {}
      sending = false;
      setChip('已提交，等待确认…', 'pending');
      setTimeout(poll, 800);
    }
  }, 4000);
}

els.allow.addEventListener('click', () => decide('allow_once'));
els.deny.addEventListener('click', () => decide('deny'));

if (!ticket) {
  showError('这个页面需要从审批通知里的链接打开。');
} else {
  poll();
  timer = setInterval(poll, 3000);
}
