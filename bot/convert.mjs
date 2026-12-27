const TOOL = process.env.TOOL ?? 'http://127.0.0.1:2022';
const get = async (path) => (await fetch(`${TOOL}/api/channels${path}`, { signal: AbortSignal.timeout(20000) })).json();

/** 视频号卡片消息里的作品 ID；不是视频号卡片时返回 undefined */
export function cardId({ MsgType, AppMsgType, Content }) {
  if (MsgType !== 49 || AppMsgType !== 51) return undefined;
  return Content.replaceAll('&lt;', '<').replaceAll('&gt;', '>').match(/<finderFeed>.*?<objectId>(\d+)<\/objectId>/s)?.[1];
}

/** 作品 ID → https://weixin.qq.com/sph/... */
export async function shortLink(objectId) {
  const status = await get('/status').catch(() => {
    throw new Error('转换工具没有启动');
  });
  if (!status.data.available) throw new Error('转换工具没连上视频号，请在容器的微信里重新打开视频号');
  const { msg, data } = await get(`/feed/share_url?oid=${objectId}`);
  if (data?.errCode !== 0) throw new Error(data?.errMsg ?? msg);
  return data.data.feedH5Url;
}
