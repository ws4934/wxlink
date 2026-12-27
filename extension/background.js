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

// 关闭时在工具栏图标上标出来，不打开侧边栏也能看到
const isEnabled = async () => (await chrome.storage.local.get({ enabled: true })).enabled;
async function showBadge() {
  chrome.action.setBadgeBackgroundColor({ color: '#6b6b6b' });
  chrome.action.setBadgeText({ text: (await isEnabled()) ? '' : '关' });
}
chrome.runtime.onStartup.addListener(showBadge);
chrome.storage.onChanged.addListener(({ enabled }) => enabled && showBadge());

// 封面地址带时效，缩小后直接存下来
async function thumbnail(url) {
  const image = await createImageBitmap(await (await fetch(url)).blob(), { resizeWidth: 144, resizeQuality: 'high' });
  const canvas = new OffscreenCanvas(image.width, image.height);
  canvas.getContext('2d').drawImage(image, 0, 0);
  const bytes = new Uint8Array(await (await canvas.convertToBlob({ type: 'image/jpeg', quality: 0.8 })).arrayBuffer());
  return `data:image/jpeg;base64,${btoa(String.fromCharCode(...bytes))}`;
}

const load = async () => (await chrome.storage.local.get({ cards: [] })).cards;
const save = (cards) => chrome.storage.local.set({ cards });

async function convert({ objectId, nickname, desc, duration, coverUrl, cover }) {
  const cards = await load();
  const known = cards.find((c) => c.objectId === objectId);
  const update = async (fields) => save((await load()).map((c) => (c.objectId === objectId ? { ...c, ...fields } : c)));

  // 短链长期有效，生成过就沿用；直链带时效，每次重新获取
  let shortLink = known?.shortLink;
  cover ??= known?.cover ?? (coverUrl && (await thumbnail(coverUrl).catch(() => undefined)));
  const card = { objectId, nickname, desc, duration, cover, coverUrl, shortLink, time: Date.now() };
  await save([card, ...cards.filter((c) => c !== known)].slice(0, MAX_CARDS));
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
  // captured：传输助手里新收到的，受总开关控制；convert：侧边栏里手动点的
  for (const card of message.cards) {
    queue = queue
      .then(async () => {
        if (message.type === 'convert' || (await isEnabled())) await convert(card);
      })
      .catch(console.error);
  }
  queue.then(() => reply());
  return true; // 保持通道打开，处理完之前后台不会被回收
});
