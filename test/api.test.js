import { afterEach, expect, test, vi } from 'vitest';
import { createShortLink, mpLogin, probeVideo } from '../extension/api.js';

const CARD = { username: 'v2_a@finder', desc: '标题#话题', nonceId: '658', feedType: '4' };
const LINK = 'https://weixin.qq.com/sph/Abc';

// routes: URL 片段 → 响应 JSON，或 ({ url, body }) => JSON；home 是公众号首页的最终地址
function mockFetch(overrides = {}) {
  const routes = {
    'mp.weixin.qq.com/?': {},
    'action=search_feeds': { base_resp: { ret: 0 }, list: [{ nonce_id: '111', export_id: 'export/other' }, { nonce_id: '658', export_id: 'export/hit' }] },
    'action=get_feed_list': { base_resp: { ret: 0 }, list: [] },
    batch_get_feed_by_exportId: ({ body }) => ({ errCode: 0, data: { feedList: [{ exportId: `${body.exportIds[0]}@assistant` }] } }),
    get_object_short_link: { errCode: 0, data: { shortUrl: LINK } },
    get_feed_info: { errCode: 0, data: { authorInfo: { nickname: '作者' }, errMsg: { type: 0 } } },
    home: 'https://mp.weixin.qq.com/cgi-bin/home?t=home/index&token=42',
    ...overrides,
  };
  const calls = [];
  vi.stubGlobal('fetch', async (url, init) => {
    const call = { url: String(url), body: init.body && JSON.parse(init.body) };
    calls.push(call);
    if (url === 'https://mp.weixin.qq.com/') return { ok: true, url: routes.home };
    const route = routes[Object.keys(routes).find((key) => String(url).includes(key))];
    return { ok: true, json: async () => (typeof route === 'function' ? route(call) : route) };
  });
  return calls;
}
afterEach(() => vi.unstubAllGlobals());

test('按 nonce 匹配作品，换成助手的 export ID 生成短链', async () => {
  const calls = mockFetch();
  expect(await createShortLink(CARD)).toBe(LINK);
  expect(new URL(calls[1].url).searchParams.get('query')).toBe('标题');
  expect(calls.find((c) => c.url.includes('get_object_short_link')).body).toEqual({ exportId: 'export/hit@assistant', nonceId: '658', scene: 40 });
  expect(calls.at(-1).body.shortUri).toBe('Abc');
});

test('搜索不到时翻作品列表', async () => {
  const calls = mockFetch({
    'action=search_feeds': { base_resp: { ret: 0 }, list: [] },
    'action=get_feed_list': ({ url }) =>
      url.includes('buffer=p2')
        ? { base_resp: { ret: 0 }, list: [{ nonce_id: '658', export_id: 'export/page2' }] }
        : { base_resp: { ret: 0 }, list: [], continue_flag: true, last_buff: 'p2' },
  });
  await createShortLink(CARD);
  expect(calls.find((c) => c.url.includes('get_object_short_link')).body.exportId).toBe('export/page2@assistant');
});

test('图文用 scene 10', async () => {
  const calls = mockFetch();
  await createShortLink({ ...CARD, feedType: '2' });
  expect(calls.find((c) => c.url.includes('get_object_short_link')).body.scene).toBe(10);
});

test.each([
  ['公众号未登录', { home: 'https://mp.weixin.qq.com/' }, '公众号后台未登录'],
  ['小程序账号', { home: 'https://mp.weixin.qq.com/wxamp/index/index?token=1' }, '小程序账号'],
  ['公众号接口报错', { 'action=search_feeds': { base_resp: { ret: 200013, err_msg: 'freq control' } } }, 'freq control'],
  ['没有匹配的作品', { 'action=search_feeds': { base_resp: { ret: 0 }, list: [{ nonce_id: '111' }] } }, '没找到这条视频'],
  ['作者作品不可见', { 'action=search_feeds': { base_resp: { ret: 0 }, acct: { ext_flag: 1 }, list: [] } }, '看不到这位作者的作品'],
  ['助手查不到作品', { batch_get_feed_by_exportId: { errCode: 0, data: { feedList: [] } } }, '助手查不到这条视频'],
  ['视频号助手过期', { get_object_short_link: { errCode: 300333 } }, '视频号助手未登录或已过期'],
  ['死链不当成功', { get_feed_info: { errCode: 0, data: { errMsg: { type: 2, title: '此内容暂时无法播放' } } } }, '此内容暂时无法播放'],
])('%s', async (_name, overrides, message) => {
  mockFetch(overrides);
  await expect(createShortLink(CARD)).rejects.toThrow(message);
});

test('mpLogin 返回 token', async () => {
  mockFetch();
  expect(await mpLogin()).toEqual({ state: 'ok', token: '42' });
});

test('probeVideo 只接受未加密的 MP4，并返回大小', async () => {
  const respond = (head) => vi.stubGlobal('fetch', async () => new Response(head, { status: 206, headers: { 'Content-Range': 'bytes 0-11/2048' } }));
  respond('\0\0\0\x20ftypisom');
  expect(await probeVideo('https://finder.video.qq.com/v')).toBe(2048);
  respond('encrypted!!!');
  await expect(probeVideo('https://finder.video.qq.com/v')).rejects.toThrow('加密');
  await expect(probeVideo('')).rejects.toThrow('没有视频地址');
});
