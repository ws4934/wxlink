import { getPublicVideoUrl, toolState } from './api.js';

const $ = (id) => document.getElementById(id);
const clone = (id) => $(id).content.firstElementChild.cloneNode(true);

/* 总开关 */
function renderEnabled(enabled) {
  $('enabled').checked = enabled;
  $('enabled-label').textContent = enabled ? '已开启' : '已暂停';
  document.body.classList.toggle('paused', !enabled);
}
$('enabled').onchange = (event) => chrome.storage.local.set({ enabled: event.target.checked });

/* 连接状态 */
async function filehelperState() {
  const tabs = await chrome.tabs.query({
    url: ['https://filehelper.weixin.qq.com/*', 'https://szfilehelper.weixin.qq.com/*'],
    discarded: false,
  });
  if (!tabs.length) return 'closed';
  for (const { id: tabId } of tabs) {
    const [{ result }] = await chrome.scripting.executeScript({
      target: { tabId },
      func: () => !!document.querySelector('.page-logined'),
    });
    if (result) return 'ok';
  }
  return 'logged-out';
}

const openFilehelper = { label: '打开网页', href: 'https://filehelper.weixin.qq.com/' };
const STATES = [
  {
    name: '传输助手',
    check: filehelperState,
    results: { ok: ['已登录'], 'logged-out': ['还没登录', openFilehelper], closed: ['网页没有打开', openFilehelper] },
  },
  {
    name: '转换工具',
    check: toolState,
    results: {
      ok: ['已连接'],
      'no-page': ['微信里没有打开视频号', { label: '打开桌面', href: 'http://127.0.0.1:3000/' }],
      down: ['没有启动，请先启动容器'],
    },
  },
].map((state) => {
  const item = clone('state-item');
  item.querySelector('.name').textContent = state.name;
  $('states').append(item);
  return { ...state, item };
});

const checkStates = () =>
  STATES.forEach(async ({ check, results, item }) => {
    const state = await check();
    const [text, fix] = results[state];
    item.className = state === 'ok' ? 'ok' : 'bad';
    item.querySelector('.text').textContent = text;
    const link = item.querySelector('a');
    link.hidden = !fix;
    if (fix) Object.assign(link, { textContent: fix.label, href: fix.href });
  });

/* 视频列表 */
const LINKS = {
  public: (card) => getPublicVideoUrl(card.shortLink), // 点击时才解析，拿到的总是新地址
  local: (card) => card.videoUrl,
  short: (card) => card.shortLink,
};

const formatDuration = (seconds) => (seconds ? `${Math.floor(seconds / 60)}:${String(Math.floor(seconds % 60)).padStart(2, '0')}` : '');
function formatTime(time) {
  const date = new Date(time);
  const today = date.toDateString() === new Date().toDateString();
  return date.toLocaleString('zh-CN', today ? { hour: '2-digit', minute: '2-digit' } : { month: 'numeric', day: 'numeric' });
}

function createItem() {
  const item = clone('card-item');
  const note = (text, bad) => {
    item.querySelector('.note').textContent = text;
    item.querySelector('.note').classList.toggle('bad', !!bad);
  };
  for (const button of item.querySelectorAll('[data-copy]')) {
    button.onclick = async () => {
      button.dataset.hint = '解析中';
      try {
        await navigator.clipboard.writeText(await LINKS[button.dataset.copy](item.card));
        note('');
        button.dataset.hint = '已复制';
        $('live').textContent = `已复制${button.textContent}`;
        setTimeout(() => delete button.dataset.hint, 1500);
      } catch (error) {
        delete button.dataset.hint;
        note(error.message, true);
      }
    };
  }
  item.querySelector('.retry').onclick = () => chrome.runtime.sendMessage({ type: 'convert', cards: [item.card] });

  item.update = (card) => {
    item.card = card;
    const cover = item.querySelector('.cover');
    cover.dataset.initial = card.nickname?.[0] ?? '';
    const image = cover.querySelector('img');
    image.hidden = !card.cover;
    if (card.cover && image.src !== card.cover) image.src = card.cover;
    cover.querySelector('.duration').textContent = formatDuration(card.duration);
    item.querySelector('.desc').textContent = card.desc || '无描述';
    item.querySelector('.author').textContent = card.nickname;
    item.querySelector('time').textContent = card.time ? formatTime(card.time) : '';
    note(card.error || (card.videoUrl ? '' : '正在转换…'), card.error);
    item.querySelector('[data-copy=public]').hidden = !card.shortLink;
    item.querySelector('[data-copy=short]').hidden = !card.shortLink;
    item.querySelector('[data-copy=local]').hidden = !card.videoUrl;
    item.querySelector('.retry').hidden = !card.error;
  };
  return item;
}

const items = new Map();
function renderCards(cards) {
  $('empty').hidden = cards.length > 0;
  $('bar').hidden = !cards.length;
  $('count').textContent = cards.length;
  const list = $('cards');
  // 复用已有节点，只移动位置变了的，避免整个列表闪动
  cards.forEach((card, index) => {
    if (!items.has(card.objectId)) items.set(card.objectId, createItem());
    const item = items.get(card.objectId);
    item.update(card);
    if (list.children[index] !== item) list.insertBefore(item, list.children[index] ?? null);
  });
  const ids = new Set(cards.map((card) => card.objectId));
  for (const [id, item] of items) {
    if (ids.has(id)) continue;
    item.remove();
    items.delete(id);
  }
}
$('clear').onclick = () => chrome.storage.local.set({ cards: [] });

chrome.storage.onChanged.addListener(({ cards, enabled }) => {
  if (cards) renderCards(cards.newValue ?? []);
  if (enabled) renderEnabled(enabled.newValue);
});
const stored = await chrome.storage.local.get({ cards: [], enabled: true });
renderEnabled(stored.enabled);
renderCards(stored.cards);
checkStates();
setInterval(() => document.hidden || checkStates(), 5000);
