// 这些站点会检查来源，扩展发出的请求要带上站点自己的 Origin / Referer。
const rule = (id, host) => ({
  id,
  condition: { initiatorDomains: [chrome.runtime.id], requestDomains: [host], resourceTypes: ['xmlhttprequest'] },
  action: {
    type: 'modifyHeaders',
    requestHeaders: [
      { header: 'Origin', operation: 'set', value: `https://${host}` },
      { header: 'Referer', operation: 'set', value: `https://${host}/` },
    ],
  },
});

export const originRules = chrome.declarativeNetRequest.updateSessionRules({
  removeRuleIds: [1, 2],
  addRules: [rule(1, 'channels.weixin.qq.com'), rule(2, 'mp.weixin.qq.com')],
});
