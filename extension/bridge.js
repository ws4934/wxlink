// 隔离世界：解析卡片并转交后台。
window.addEventListener('message', (event) => {
  if (event.source !== window || event.data?.source !== 'sph-hook') return;
  const cards = event.data.contents.map(parseCard).filter(Boolean);
  if (cards.length) chrome.runtime.sendMessage({ type: 'captured', cards });
});
