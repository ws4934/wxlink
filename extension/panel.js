import { assistantLogin, mpLogin } from './api.js';
import { originRules } from './origin.js';

const $ = (id) => document.getElementById(id);
const clone = (id) => $(id).content.firstElementChild.cloneNode(true);

async function filehelperLogin() {
  const tabs = await chrome.tabs.query({
    url: ['https://filehelper.weixin.qq.com/*', 'https://szfilehelper.weixin.qq.com/*'],
    discarded: false,
  });
  if (!tabs.length) return { state: 'closed' };
  for (const { id: tabId } of tabs) {
    const [{ result }] = await chrome.scripting.executeScript({
      target: { tabId },
      func: () => !!document.querySelector('.page-logined'),
    });
    if (result) return { state: 'ok' };
  }
  return { state: 'logged-out' };
}

const LABELS = { ok: '已登录', 'logged-out': '未登录', closed: '页面未打开', miniprogram: '当前是小程序账号，请换公众号' };
const LOGINS = [
  { name: '文件传输助手', url: 'https://filehelper.weixin.qq.com/', check: filehelperLogin },
  { name: '视频号助手', url: 'https://channels.weixin.qq.com/platform', check: assistantLogin },
  { name: '公众号后台', url: 'https://mp.weixin.qq.com/', check: mpLogin },
].map((login) => {
  const item = clone('login-item');
  item.querySelector('.name').textContent = login.name;
  item.querySelector('a').href = login.url;
  $('logins').append(item);
  return { ...login, item };
});

const checkLogins = () =>
  LOGINS.map(async ({ item, check }) => {
    const label = item.querySelector('.state');
    label.className = 'state';
    label.textContent = '检查中…';
    const { state, nickname } = await check().catch((error) => ({ state: 'error', nickname: error.message }));
    label.textContent = [LABELS[state] ?? '检查失败', nickname].filter(Boolean).join(' · ');
    label.classList.add(state === 'ok' ? 'ok' : 'bad');
  });

function renderResult(row, card, { label, value, error }) {
  const button = row.querySelector('button');
  row.classList.add(value ? 'ok' : error ? 'bad' : 'pending');
  row.querySelector('.text').textContent = label || error || '处理中…';
  button.textContent = value ? '复制' : '重试';
  button.onclick = async () => {
    if (!value) return chrome.runtime.sendMessage({ type: 'cards', cards: [card] });
    await navigator.clipboard.writeText(value);
    button.textContent = '已复制';
  };
}

function renderCards(cards) {
  $('empty').hidden = cards.length > 0;
  $('clear').hidden = !cards.length;
  $('cards').replaceChildren(
    ...cards.map((card) => {
      const item = clone('card-item');
      item.querySelector('.desc').textContent = card.desc || '（无描述）';
      item.querySelector('.author').textContent = card.nickname;
      renderResult(item.querySelector('.video'), card, {
        label: card.videoSize && `视频直链可用（${(card.videoSize / 1048576).toFixed(1)} MB）`,
        value: card.videoSize && card.videoUrl,
        error: card.videoError,
      });
      renderResult(item.querySelector('.sph'), card, { label: card.url, value: card.url, error: card.error });
      return item;
    }),
  );
}

$('refresh').onclick = checkLogins;
$('clear').onclick = () => chrome.storage.local.set({ cards: [] });
chrome.storage.onChanged.addListener(({ cards }) => cards && renderCards(cards.newValue ?? []));
renderCards((await chrome.storage.local.get({ cards: [] })).cards);

await originRules;
checkLogins();
