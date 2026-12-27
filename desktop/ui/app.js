const $ = (id) => document.getElementById(id);
const clone = (id) => $(id).content.firstElementChild.cloneNode(true);

async function request(method, path, body) {
  const response = await fetch(path, { method, body: body === undefined ? undefined : JSON.stringify(body) });
  const text = await response.text();
  if (!response.ok) throw new Error(text ? (text.startsWith('{') ? JSON.parse(text).error : text.trim()) : '操作失败，请重试');
  return text ? JSON.parse(text) : undefined;
}

let toastTimer;
function toast(text) {
  $('toast').textContent = text;
  $('toast').classList.add('shown');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => $('toast').classList.remove('shown'), 1800);
}
// 所有操作统一在这里提示错误，并立即刷新界面
const act = (run) => async (event) => {
  try {
    await run(event);
  } catch (error) {
    toast(error.message);
  }
  refresh();
};

/* 登录 */
let loginId;
async function login(id) {
  loginId = (await request('POST', `/api/reply/accounts/${id}/login`)).id;
  $('login').showModal();
}
$('add').onclick = act(() => login('new'));
$('login-cancel').onclick = () => $('login').close();
$('login').onclose = act(async () => {
  const account = accounts.find((a) => a.id === loginId);
  loginId = undefined;
  // 没登录成功的新账号不留下
  if (account && !account.nickname) await request('DELETE', `/api/reply/accounts/${account.id}`);
});
function renderLogin() {
  const account = accounts.find((a) => a.id === loginId);
  if (!account) return;
  if (account.status === 'online') {
    $('login').close();
    toast(`${account.nickname} 已登录`);
    return;
  }
  $('qrcode').hidden = !account.qrcode;
  if (account.qrcode && $('qrcode').src !== account.qrcode) $('qrcode').src = account.qrcode;
  $('login-hint').textContent = { waiting: account.qrcode ? '用要转发视频的那个微信扫码' : '正在获取二维码…', scanned: '已扫码，请在手机上点登录', offline: '二维码已失效，请取消后重试' }[account.status];
}

/* 账号 */
let accounts = [];
const ACCOUNT_STATUS = { online: '在线', waiting: '等待扫码', scanned: '等待手机确认', offline: '已掉线' };
function renderAccounts() {
  $('accounts').replaceChildren(
    ...accounts.filter((a) => a.nickname).map((account) => {
      const item = clone('account');
      item.className = account.status;
      item.querySelector('.initial').textContent = [...account.nickname][0];
      item.querySelector('strong').textContent = account.nickname;
      item.querySelector('small').textContent = ACCOUNT_STATUS[account.status];
      item.querySelector('.relogin').hidden = account.status !== 'offline';
      item.querySelector('.relogin').onclick = act(() => login(account.id));
      item.querySelector('.remove').onclick = act(() => request('DELETE', `/api/reply/accounts/${account.id}`));
      return item;
    }),
  );
}

/* 转发记录 */
function formatTime(time) {
  const date = new Date(time);
  const today = date.toDateString() === new Date().toDateString();
  return date.toLocaleString('zh-CN', { ...(!today && { month: 'numeric', day: 'numeric' }), hour: '2-digit', minute: '2-digit' });
}
const LINKS = {
  short: async (record) => record.link,
  public: async (record) => (await request('GET', `/api/reply/public_url?link=${encodeURIComponent(record.link)}`)).url,
};
function createRecord(record) {
  const item = clone('record');
  item.querySelector('.cover').dataset.initial = [...record.nickname][0] ?? '';
  const image = item.querySelector('img');
  image.onerror = () => image.remove();
  image.src = record.cover.replace(/^https?:\/\/wxapp\.tc\.qq\.com/, 'https://finder.video.qq.com');
  item.querySelector('.desc').textContent = record.desc || '无描述';
  item.querySelector('.author').textContent = record.nickname;
  item.querySelector('.from').textContent = `来自 ${record.account}`;
  item.querySelector('time').textContent = formatTime(record.time);
  item.querySelector('.error').textContent = record.error;
  item.querySelector('.pending').hidden = !!(record.link || record.error);
  item.querySelector('.actions').hidden = !record.link;
  for (const button of item.querySelectorAll('[data-kind]')) {
    button.onclick = act(async () => {
      button.disabled = true;
      try {
        await request('POST', '/app/copy', await LINKS[button.dataset.kind](record));
        toast(`已复制${button.textContent}`);
      } finally {
        button.disabled = false;
      }
    });
  }
  return item;
}
let shown = '';
function renderRecords(records) {
  $('empty').hidden = records.length > 0;
  $('records').hidden = $('clear').hidden = !records.length;
  const key = JSON.stringify(records);
  if (key === shown) return; // 没有变化就不重建，避免封面闪动
  shown = key;
  $('records').replaceChildren(...records.map(createRecord));
}

/* 状态 */
$('power').onchange = act(async () => {
  $('power').disabled = true;
  await request('PUT', '/app/running', $('power').checked).finally(() => ($('power').disabled = false));
});
$('open-wechat').onclick = act(() => request('POST', '/app/wechat'));
$('autostart').onchange = act(() => request('PUT', '/app/autostart', $('autostart').checked));
$('reply').onchange = act((event) => request('PUT', '/api/reply/settings', { reply: event.target.value }));
$('clear').onclick = act(() => request('DELETE', '/api/reply/records'));

async function refresh() {
  const state = await request('GET', '/app/state');
  const { ready, running, reply } = state;
  if (!$('power').disabled) $('power').checked = running;
  $('power-label').textContent = !running ? '已停止' : ready ? '运行中' : '正在启动…';
  $('power-note').textContent = !running ? state.error || '网络设置已还原' : ready ? '转发视频就会自动回复' : '';
  $('wechat').hidden = !ready;
  $('channels-ok').hidden = !state.channels;
  $('channels-missing').hidden = state.channels;
  $('autostart').checked = state.autostart;
  $('add').disabled = $('reply').disabled = !ready;
  if (!reply) return;
  accounts = reply.accounts;
  document.querySelector(`[name=reply][value=${reply.reply}]`).checked = true;
  renderAccounts();
  renderRecords(reply.records ?? []);
  if (loginId) renderLogin();
}
refresh();
setInterval(() => refresh().catch(() => {}), 1500);
