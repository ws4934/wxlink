// 作品 ID → sph 短链 / 视频直链，都由本机的 wx_channels_download 提供。
const TOOL = 'http://127.0.0.1:2022';

const fetchJson = async (path) => (await fetch(`${TOOL}/api/channels${path}`, { signal: AbortSignal.timeout(20000) })).json();

export async function toolState() {
  try {
    const { data } = await fetchJson('/status');
    return data.available ? 'ok' : 'no-page';
  } catch {
    return 'down';
  }
}

async function query(path) {
  const state = await toolState();
  if (state === 'down') throw new Error('转换工具没有启动');
  if (state === 'no-page') throw new Error('请在转换工具的微信里打开视频号页面');

  const { msg, data } = await fetchJson(path);
  if (data?.errCode !== 0) throw new Error(`转换失败：${data?.errMsg ?? msg}`);
  return data.data;
}

export const getShortLink = async (objectId) => (await query(`/feed/share_url?oid=${objectId}`)).feedH5Url;

export async function getVideoUrl(objectId) {
  const { object } = await query(`/feed/profile?oid=${objectId}`);
  const { url, urlToken, decodeKey } = object.objectDesc.media[0];
  // 微信给的地址是加密的，经工具的 /play 在本机解密后才能播放
  return `${TOOL}/play?${new URLSearchParams({ url: url + urlToken, key: decodeKey || '' })}`;
}
