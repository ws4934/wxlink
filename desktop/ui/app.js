const $ = (id) => document.getElementById(id);
const clone = (id) => $(id).content.firstElementChild.cloneNode(true);

async function request(method, path, body) {
  const response = await fetch(path, { method, body: body === undefined ? undefined : JSON.stringify(body) });
  const text = await response.text();
  if (!response.ok) throw new Error(text ? (text.startsWith('{') ? JSON.parse(text).error : text.trim()) : '操作失败，请重试');
  if (!text) return undefined;
  const data = JSON.parse(text);
  if (data.code) throw new Error(data.msg); // 转换工具出错时也返回 200
  return data;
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
// 企业微信打开的视频自带直链，大约一天后过期，过期了再走第三方解析
const fresh = (record) => record.video && Date.now() - record.time < 12 * 3600 * 1000;
const LINKS = {
  short: async (record) => record.link,
  public: async (record) =>
    fresh(record) ? record.video : (await request('GET', `/api/reply/public_url?link=${encodeURIComponent(record.link)}`)).url,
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
  item.querySelector('[data-kind=short]').hidden = !record.link;
  item.querySelector('[data-kind=public]').hidden = !record.link && !fresh(record);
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

/* 设置 */
function showSettings(on) {
  $('settings').hidden = !on;
  $('history').hidden = on;
  $('settings-open').setAttribute('aria-pressed', on);
}
$('settings-open').onclick = () => showSettings($('settings').hidden);
$('settings-close').onclick = () => showSettings(false);

const CERTIFICATES = {
  mitmproxy: ['mitmproxy 证书', '和你电脑上的 mitmproxy 共用一张，已经在用就不用管'],
  sunny_net: ['工具自带证书', '所有人都是同一张，私钥是公开的，建议换成专属证书'],
  generated: ['本机专属证书', '只有这台电脑有，最安全'],
  configured: ['自定义证书', '在配置文件里指定的'],
};
function badge(element, good, text) {
  element.textContent = text;
  element.className = `badge ${good ? 'good' : 'bad'}`;
}
let certificate;
async function refreshNetwork() {
  $('certificate').hidden = $('proxy').hidden = !ready;
  if (!ready) return;
  const status = (await request('GET', '/api/proxy/status')).data;
  const proxy = status.system_proxy;
  certificate = status.certificate;
  const [name, note] = CERTIFICATES[certificate.source] ?? [certificate.name, ''];
  const expiry = new Date(certificate.detail.not_after);
  $('cert-name').textContent = certificate.trusted ? name : '还没有安装证书';
  $('cert-note').textContent = certificate.trusted ? `${note}。${expiry.getFullYear()} 年 ${expiry.getMonth() + 1} 月到期` : '不安装就换不了链接。会生成一张只有这台电脑有的证书';
  badge($('cert-state'), certificate.trusted, certificate.trusted ? '已安装' : '未安装');
  $('cert-install').hidden = certificate.trusted;
  $('cert-own').hidden = !certificate.trusted || certificate.source === 'generated';
  $('cert-drop').hidden = !certificate.trusted;

  const { current, matched, enabled } = proxy;
  badge($('proxy-state'), matched, matched ? '已接管' : '未接管');
  $('proxy-note').textContent = matched
    ? `${current.device} · ${current.hostname}:${current.port}`
    : enabled && current ? `被其他软件改成了 ${current.hostname}:${current.port}，现在换不了链接` : '系统代理是关闭的，现在换不了链接';
  $('proxy-take').hidden = matched;
}
// 操作期间按钮不可点，结束后重新读取状态
const network = (run) =>
  act(async (event) => {
    event.currentTarget.disabled = true;
    try {
      await run();
    } finally {
      event.target.disabled = false;
      await refreshNetwork();
    }
  });
const installCertificate = network(async () => {
  toast('请在弹出的窗口里输入 Mac 密码');
  // 专属证书已经生成过，只是没装上：直接安装
  if (certificate.source === 'generated') await request('POST', '/api/proxy/certificate/install');
  else await request('POST', '/app/certificate/own');
  toast('证书已安装，请重新打开视频号页面');
});
$('cert-install').onclick = $('cert-own').onclick = installCertificate;
$('cert-drop').onclick = () => {
  $('confirm-text').textContent =
    '卸载后换不了链接，需要时可以重新安装。' + (certificate.source === 'mitmproxy' ? '这张证书是 mitmproxy 的，卸载后你电脑上的 mitmproxy 也要重新装证书才能用。' : '');
  $('confirm').showModal();
};
$('confirm-no').onclick = () => $('confirm').close();
$('confirm-yes').onclick = network(async () => {
  $('confirm').close();
  if (certificate.source === 'generated') await request('DELETE', '/app/certificate/own');
  else await request('POST', '/api/proxy/certificate/uninstall_by_name', { name: certificate.name });
  toast('证书已卸载');
});
$('proxy-take').onclick = network(() => request('POST', '/api/proxy/system/enable'));

const readLog = async () => (await (await fetch('/app/log')).text()) || '还没有日志';
$('log-show').onclick = act(async () => {
  const show = $('log').hidden;
  if (show) $('log').textContent = await readLog();
  $('log').hidden = !show;
  $('log-show').textContent = show ? '收起' : '查看';
  $('log-show').setAttribute('aria-expanded', show);
  $('log').scrollTop = $('log').scrollHeight;
});
$('log-copy').onclick = act(async () => {
  await request('POST', '/app/copy', await readLog());
  toast('已复制日志');
});
$('folder').onclick = act(() => request('POST', '/app/folder'));

/* 第一次使用的引导 */
function renderSetup(channels) {
  const steps = { cert: !!certificate?.trusted, account: accounts.some((a) => a.nickname), channels };
  for (const [name, done] of Object.entries(steps)) $(`step-${name}`).classList.toggle('done', done);
  // 视频号会偶尔断开，已经用过之后由左边单独提示，不再整页引导
  const needed = ready && !!certificate && (!steps.cert || !steps.account);
  $('setup').hidden = !needed;
  if (needed) $('empty').hidden = $('records').hidden = $('clear').hidden = true;
}
$('step-cert').querySelector('button').onclick = installCertificate;
$('step-account').querySelector('button').onclick = act(() => login('new'));
$('step-channels').querySelector('button').onclick = act(() => request('POST', '/app/wechat'));

/* 状态 */
let ready = false;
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
  const { running, reply } = state;
  if (ready !== state.ready) {
    ready = state.ready;
    await refreshNetwork().catch(() => {});
  }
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
  renderSetup(state.channels);
  if (loginId) renderLogin();
}
refresh();
setInterval(() => refresh().catch(() => {}), 1500);
// 证书和代理可能在软件外面被改，隔一会儿查一次
setInterval(() => refreshNetwork().catch(() => {}), 10000);
