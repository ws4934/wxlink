import { afterEach, expect, test, vi } from 'vitest';
import { getLocalVideoUrl, getPublicVideoUrl, getShortLink, toolState } from '../extension/api.js';

const ID = '14922772523523115026';

// 状态接口固定返回 available，其余请求返回 body
function mockTool(body, available = true) {
  const calls = [];
  vi.stubGlobal('fetch', async (url) => {
    calls.push(url);
    return { json: async () => (url.endsWith('/status') ? { code: 0, data: { available } } : body) };
  });
  return calls;
}
afterEach(() => vi.unstubAllGlobals());

test('用作品 ID 换短链', async () => {
  const calls = mockTool({ code: 0, data: { errCode: 0, data: { feedH5Url: 'https://weixin.qq.com/sph/Abc' } } });
  expect(await getShortLink(ID)).toBe('https://weixin.qq.com/sph/Abc');
  expect(calls[1]).toBe(`http://127.0.0.1:2022/api/channels/feed/share_url?oid=${ID}`);
});

test('本机直链经工具解密，地址参数完整保留', async () => {
  const media = [{ url: 'https://finder.video.qq.com/v?encfilekey=a+b', urlToken: '&token=c%2Fd', decodeKey: '123' }];
  const calls = mockTool({ code: 0, data: { errCode: 0, data: { object: { objectDesc: { media } } } } });
  const url = new URL(await getLocalVideoUrl(ID));
  expect(calls[1]).toBe(`http://127.0.0.1:2022/api/channels/feed/profile?oid=${ID}`);
  expect(url.origin + url.pathname).toBe('http://127.0.0.1:2022/play');
  expect(Object.fromEntries(url.searchParams)).toEqual({ url: 'https://finder.video.qq.com/v?encfilekey=a+b&token=c%2Fd', key: '123' });
});

test('工具报错时带上原因', async () => {
  mockTool({ code: 400, msg: 'missing oid' });
  await expect(getShortLink(ID)).rejects.toThrow('missing oid');
  mockTool({ code: 0, msg: '成功', data: { errCode: 1011, errMsg: 'timeout' } });
  await expect(getLocalVideoUrl(ID)).rejects.toThrow('timeout');
});

test('工具未就绪', async () => {
  mockTool({}, false);
  expect(await toolState()).toBe('no-page');
  await expect(getShortLink(ID)).rejects.toThrow('打开视频号页面');
  vi.stubGlobal('fetch', async () => { throw new TypeError('Failed to fetch'); });
  expect(await toolState()).toBe('down');
  await expect(getShortLink(ID)).rejects.toThrow('没有启动');
});

test('用短链解析公网直链', async () => {
  const link = 'https://weixin.qq.com/sph/Abc';
  const fetch = vi.fn(async () => ({ json: async () => ({ data: { feedInfo: { videoUrl: 'https://finder.video.qq.com/v' } } }) }));
  vi.stubGlobal('fetch', fetch);
  expect(await getPublicVideoUrl(link)).toBe('https://finder.video.qq.com/v');
  expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({ url: link });
  mockTool({ error: 'missing wx_export_id' });
  await expect(getPublicVideoUrl(link)).rejects.toThrow('missing wx_export_id');
});
