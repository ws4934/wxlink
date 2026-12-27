// 把 AddMsgList 里视频号卡片的 Content 还原成 XML 并取出字段。
(() => {
  const ENTITIES = { lt: '<', gt: '>', quot: '"', '#39': "'", amp: '&' };

  const CP1252 = new Map(
    [...new TextDecoder('windows-1252').decode(Uint8Array.from({ length: 256 }, (_, i) => i))].map((ch, i) => [ch, i]),
  );

  // UTF-8 被按 Windows-1252 解码时还原；本来就正常的文本原样返回。
  function fixMojibake(text) {
    const bytes = Array.from(text, (ch) => CP1252.get(ch));
    if (bytes.includes(undefined)) return text;
    try {
      return new TextDecoder('utf-8', { fatal: true }).decode(Uint8Array.from(bytes));
    } catch {
      return text;
    }
  }

  // 网页版微信把 emoji 换成 <span class="emoji emoji1f60a"></span>
  const restoreEmoji = (text) =>
    text.replace(/<span class="emoji emoji([0-9a-f]+)"><\/span>/g, (_, hex) =>
      String.fromCodePoint(...(hex.match(/1f[0-9a-f]{3}|[0-9a-f]{4}/g) ?? []).map((h) => parseInt(h, 16))),
    );

  globalThis.parseCard = (content) => {
    // 只反转义一次：&amp;amp; 要留成 &amp; 给 XML 解析器
    const unescaped = content.replace(/&(lt|gt|quot|#39|amp);/g, (_, name) => ENTITIES[name]).replace(/<br\s*\/?>/g, '\n');
    const xml = new DOMParser().parseFromString(restoreEmoji(fixMojibake(unescaped)).trim(), 'text/xml');
    const text = (tag) => xml.querySelector(`appmsg > finderFeed > ${tag}`)?.textContent.trim() ?? '';

    const card = {
      objectId: text('objectId'),
      nonceId: text('objectNonceId').split('_')[0],
      username: text('username'),
      nickname: text('nickname'),
      desc: text('desc'),
      feedType: text('feedType'),
      // 同一文件的 https 域名，视频号前端也是这样替换的
      videoUrl: text('mediaList > media > url').replace('http://wxapp.tc.qq.com', 'https://finder.video.qq.com'),
    };
    return card.objectId && card.nonceId && card.username ? card : null;
  };
})();
