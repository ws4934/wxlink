// 作品 ID → sph 短链 / 本机直链：本机的 wx_channels_download
// sph 短链 → 公网直链：第三方解析服务
const TOOL = 'http://127.0.0.1:2022';
const PARSER = 'https://sph.allconning.com/api/fetch_video_profile';

const fetchJson = async (url, init) => (await fetch(url, { signal: AbortSignal.timeout(20000), ...init })).json();
const fetchTool = (path) => fetchJson(`${TOOL}/api/channels${path}`);

export async function toolState() {
  try {
    const { data } = await fetchTool('/status');
    return data.available ? 'ok' : 'no-page';
  } catch {
    return 'down';
  }
}

async function query(path) {
  const state = await toolState();
  if (state === 'down') throw new Error('转换工具没有启动');
  if (state === 'no-page') throw new Error('请在转换工具的微信里打开视频号页面');

  const { msg, data } = await fetchTool(path);
  if (data?.errCode !== 0) throw new Error(`转换失败：${data?.errMsg ?? msg}`);
  return data.data;
}

export const getShortLink = async (objectId) => (await query(`/feed/share_url?oid=${objectId}`)).feedH5Url;

export async function getLocalVideoUrl(objectId) {
  const { object } = await query(`/feed/profile?oid=${objectId}`);
  const { url, urlToken, decodeKey } = object.objectDesc.media[0];
  // 微信给的地址是加密的，经工具的 /play 在本机解密后才能播放
  return `${TOOL}/play?${new URLSearchParams({ url: url + urlToken, key: decodeKey || '' })}`;
}

export async function getPublicVideoUrl(shortLink) {
  const { error, data } = await fetchJson(PARSER, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ url: shortLink }),
  });
  const url = data?.feedInfo?.videoUrl;
  if (!url) throw new Error(`第三方解析失败：${error ?? data?.errMsg?.title ?? '没有视频地址'}`);
  return url;
}
