import { getLocalVideoUrl, getShortLink } from './api.js';

const FILEHELPER = ['https://filehelper.weixin.qq.com/*', 'https://szfilehelper.weixin.qq.com/*'];
const MAX_CARDS = 100;

chrome.runtime.onInstalled.addListener(async () => {
  chrome.sidePanel.setPanelBehavior({ openPanelOnActionClick: true });
  // 已经打开的传输助手页面不用刷新也能用
  for (const { id: tabId } of await chrome.tabs.query({ url: FILEHELPER, discarded: false })) {
    chrome.scripting.executeScript({ target: { tabId }, files: ['hook.js'], world: 'MAIN' });
    chrome.scripting.executeScript({ target: { tabId }, files: ['card.js', 'bridge.js'] });
  }
});

const load = async () => (await chrome.storage.local.get({ cards: [] })).cards;
const save = (cards) => chrome.storage.local.set({ cards });

async function convert({ objectId, nickname, desc }) {
  const cards = await load();
  const known = cards.find((c) => c.objectId === objectId);
  const update = async (fields) => save((await load()).map((c) => (c.objectId === objectId ? { ...c, ...fields } : c)));

  // 短链长期有效，生成过就沿用；直链带时效，每次重新获取
  let shortLink = known?.shortLink;
  await save([{ objectId, nickname, desc, shortLink }, ...cards.filter((c) => c !== known)].slice(0, MAX_CARDS));
  try {
    if (!shortLink) {
      shortLink = await getShortLink(objectId);
      await update({ shortLink });
    }
    await update({ videoUrl: await getLocalVideoUrl(objectId) });
  } catch (error) {
    await update({ error: error.message });
  }
}

// 串行处理：避免存储读写互相覆盖，也避免短时间内请求过多。
let queue = Promise.resolve();
chrome.runtime.onMessage.addListener((message, _sender, reply) => {
  if (message.type !== 'cards') return;
  for (const card of message.cards) queue = queue.then(() => convert(card)).catch(console.error);
  queue.then(() => reply());
  return true; // 保持通道打开，处理完之前后台不会被回收
});
