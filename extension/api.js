// 卡片 → export ID（公众号后台）→ 短链（视频号助手）→ 校验（预览接口）
const MP = 'https://mp.weixin.qq.com';
const CHANNELS = 'https://channels.weixin.qq.com';
const ASSISTANT = `${CHANNELS}/cgi-bin/mmfinderassistant-bin`;
const MAX_PAGES = 10;

async function request(url, init) {
  const response = await fetch(url, { credentials: 'include', signal: AbortSignal.timeout(15000), ...init });
  if (!response.ok) throw new Error(`请求失败（HTTP ${response.status}）`);
  return response;
}

const post = async (url, body) =>
  (await request(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })).json();

// 已登录时首页会跳到带 token 的地址；小程序账号跳到 /wxamp/，没有视频号查询功能。
export async function mpLogin() {
  const url = new URL((await request(`${MP}/`)).url);
  const token = url.searchParams.get('token');
  if (!token) return { state: 'logged-out' };
  if (url.pathname.startsWith('/wxamp/')) return { state: 'miniprogram' };
  return { state: 'ok', token };
}

export async function assistantLogin() {
  const { errCode, data } = await post(`${ASSISTANT}/auth/auth_data`, {});
  return errCode === 0 ? { state: 'ok', nickname: data.finderUser?.nickname } : { state: 'logged-out' };
}

async function* feeds(token, params) {
  let buffer = '';
  for (let page = 0; page < MAX_PAGES; page++) {
    const query = new URLSearchParams({ ...params, buffer, count: 15, scene: 0, token, lang: 'zh_CN', f: 'json', ajax: 1 });
    const { base_resp, list = [], continue_flag, last_buff } = await (await request(`${MP}/cgi-bin/videosnap?${query}`)).json();
    if (base_resp?.ret) throw new Error(`公众号后台查询失败：${base_resp.err_msg}（${base_resp.ret}）`);
    yield* list;
    if (!continue_flag || !last_buff) return;
    buffer = last_buff;
  }
}

// nonce 前缀能唯一对应作品，用它确认找到的就是卡片里那条。
async function findExportId({ username, desc, nonceId }) {
  const { state, token } = await mpLogin();
  if (state === 'miniprogram') throw new Error('公众号后台当前登录的是小程序账号，请换成公众号');
  if (state !== 'ok') throw new Error('公众号后台未登录');

  const keyword = desc.split(/[#\n]/)[0].trim();
  const searches = [{ action: 'get_feed_list', username }];
  if (keyword) searches.unshift({ action: 'search_feeds', username, query: keyword });
  for (const params of searches) {
    for await (const feed of feeds(token, params)) {
      if (String(feed.nonce_id).split('_')[0] === nonceId) return feed.export_id;
    }
  }
  throw new Error('在公众号后台没找到这条视频，可能已删除或不公开');
}

export async function createShortLink(card) {
  const exportId = await findExportId(card);

  const { errCode, data } = await post(`${ASSISTANT}/post/get_object_short_link`, {
    exportId,
    nonceId: card.nonceId,
    scene: card.feedType === '2' ? 10 : 40, // 与视频号助手前端一致：图文 10，视频 40
  });
  if (errCode >= 300330 && errCode < 300350) throw new Error('视频号助手未登录或已过期');
  if (!data?.shortUrl) throw new Error(`生成短链失败（${errCode}）`);

  // 接口对打不开的短链也返回成功，必须用预览接口确认。
  const preview = await post(`${CHANNELS}/finder-preview/api/feed/get_feed_info`, {
    baseReq: { generalToken: '' },
    shortUri: data.shortUrl.split('/').pop(),
  });
  if (!preview.data?.authorInfo?.nickname) throw new Error(`短链打不开：${preview.data?.errMsg?.title ?? '预览接口异常'}`);
  return data.shortUrl;
}
