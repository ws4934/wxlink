// 页面主世界：旁听 webwxsync 响应，把视频号卡片消息交给 bridge.js。
(() => {
  if (window.__sphHooked) return;
  window.__sphHooked = true;

  const { open } = XMLHttpRequest.prototype;
  XMLHttpRequest.prototype.open = function (method, url, ...rest) {
    if (String(url).includes('/webwxsync')) {
      this.addEventListener('load', () => {
        let messages;
        try {
          messages = JSON.parse(this.responseText).AddMsgList ?? [];
        } catch {
          return; // 非 JSON 响应由页面自己处理
        }
        const contents = messages
          .filter((m) => m.MsgType === 49 && m.AppMsgType === 51 && m.ToUserName === 'filehelper')
          .map((m) => m.Content);
        if (contents.length) window.postMessage({ source: 'sph-hook', contents }, location.origin);
      });
    }
    return open.call(this, method, url, ...rest);
  };
})();
