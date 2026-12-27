// 作品 ID → sph 短链（wx_channels_download）→ 视频直链（解析服务）
const TOOL = 'http://127.0.0.1:2022/api/channels';
const PARSER = 'https://sph.allconning.com/api/fetch_video_profile';

const fetchJson = async (url, init) => (await fetch(url, { signal: AbortSignal.timeout(20000), ...init })).json();

export async function toolState() {
  try {
    const { data } = await fetchJson(`${TOOL}/status`);
    return data.available ? 'ok' : 'no-page';
  } catch {
    return 'down';
  }
}

export async function getShortLink(objectId) {
  const state = await toolState();
  if (state === 'down') throw new Error('转换工具没有启动');
  if (state === 'no-page') throw new Error('请在转换工具的微信里打开视频号页面');

  const { msg, data } = await fetchJson(`${TOOL}/feed/share_url?oid=${objectId}`);
  const url = data?.data?.feedH5Url;
  if (!url) throw new Error(`没有拿到短链：${data?.errMsg ?? msg}`);
  return url;
}

export async function getVideoUrl(shortLink) {
  const { error, data } = await fetchJson(PARSER, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ url: shortLink }),
  });
  const url = data?.feedInfo?.videoUrl;
  if (!url) throw new Error(`解析直链失败：${error ?? data?.errMsg?.title ?? '没有视频地址'}`);
  return url;
}
