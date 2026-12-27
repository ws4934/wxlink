import { getPublicVideoUrl, toolState } from './api.js';

const $ = (id) => document.getElementById(id);
const clone = (id) => $(id).content.firstElementChild.cloneNode(true);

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

const STATES = [
  { name: '文件传输助手', check: filehelperState, labels: { ok: '已登录', 'logged-out': '未登录', closed: '网页未打开' } },
  { name: '转换工具', check: toolState, labels: { ok: '已连接', 'no-page': '已启动，请在它的微信里打开视频号', down: '未启动' } },
].map((state) => {
  const item = clone('state-item');
  item.querySelector('.name').textContent = state.name;
  $('states').append(item);
  return { ...state, label: item.querySelector('.state') };
});

const checkStates = () =>
  STATES.forEach(async ({ check, label, labels }) => {
    const state = await check();
    label.textContent = labels[state];
    label.className = `state ${state === 'ok' ? 'ok' : 'bad'}`;
  });

// getValue 可以是异步的：公网直链点击时才去解析
function copyButton(button, visible, getValue, onError) {
  button.hidden = !visible;
  button.onclick = async () => {
    button.disabled = true;
    try {
      await navigator.clipboard.writeText(await getValue());
      button.textContent = '已复制';
    } catch (error) {
      onError(error.message);
    }
    button.disabled = false;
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
      const result = item.querySelector('.result');
      const show = (state, text) => {
        result.className = `result ${state}`;
        result.querySelector('.text').textContent = text;
      };
      show(card.videoUrl ? 'ok' : card.error ? 'bad' : 'pending', card.videoUrl ? '已完成，点击复制' : card.error || '处理中…');
      const fail = (message) => show('bad', message);
      copyButton(result.querySelector('.copy-link'), card.shortLink, () => card.shortLink, fail);
      copyButton(result.querySelector('.copy-public'), card.shortLink, () => getPublicVideoUrl(card.shortLink), fail);
      copyButton(result.querySelector('.copy-video'), card.videoUrl, () => card.videoUrl, fail);
      const retry = result.querySelector('.retry');
      retry.hidden = !!card.videoUrl;
      retry.onclick = () => chrome.runtime.sendMessage({ type: 'cards', cards: [card] });
      return item;
    }),
  );
}

$('refresh').onclick = checkStates;
window.addEventListener('focus', checkStates);
$('clear').onclick = () => chrome.storage.local.set({ cards: [] });
chrome.storage.onChanged.addListener(({ cards }) => cards && renderCards(cards.newValue ?? []));
renderCards((await chrome.storage.local.get({ cards: [] })).cards);
checkStates();
