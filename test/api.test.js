import { afterEach, expect, test, vi } from 'vitest';
import { getShortLink, getVideoUrl, toolState } from '../extension/api.js';

const LINK = 'https://weixin.qq.com/sph/Abc';
const reply = (body) => async () => ({ json: async () => body });

// 状态接口固定返回已连接，其余请求交给 respond
function mockTool(respond, available = true) {
  const calls = [];
  vi.stubGlobal('fetch', async (url, init) => {
    calls.push({ url, body: init.body });
    return url.endsWith('/status') ? { json: async () => ({ code: 0, data: { available } }) } : respond();
  });
  return calls;
}
afterEach(() => vi.unstubAllGlobals());

test('用作品 ID 换短链', async () => {
  const calls = mockTool(reply({ code: 0, msg: '成功', data: { errCode: 0, errMsg: 'ok', data: { feedH5Url: LINK } } }));
  expect(await getShortLink('14922772523523115026')).toBe(LINK);
  expect(calls[1].url).toBe('http://127.0.0.1:2022/api/channels/feed/share_url?oid=14922772523523115026');
});

test('工具报错时带上原因', async () => {
  mockTool(reply({ code: 400, msg: 'missing oid' }));
  await expect(getShortLink('1')).rejects.toThrow('missing oid');
  mockTool(reply({ code: 0, msg: '成功', data: { errCode: 1011, errMsg: 'timeout' } }));
  await expect(getShortLink('1')).rejects.toThrow('timeout');
});

test('工具未就绪', async () => {
  mockTool(reply({}), false);
  expect(await toolState()).toBe('no-page');
  await expect(getShortLink('1')).rejects.toThrow('打开视频号页面');
  vi.stubGlobal('fetch', async () => { throw new TypeError('Failed to fetch'); });
  expect(await toolState()).toBe('down');
  await expect(getShortLink('1')).rejects.toThrow('没有启动');
});

test('用短链换直链', async () => {
  const calls = mockTool(reply({ errCode: 0, data: { feedInfo: { videoUrl: 'https://finder.video.qq.com/v' } } }));
  expect(await getVideoUrl(LINK)).toBe('https://finder.video.qq.com/v');
  expect(JSON.parse(calls[0].body)).toEqual({ url: LINK });
});

test('解析失败时带上原因', async () => {
  mockTool(reply({ error: 'missing wx_export_id' }));
  await expect(getVideoUrl(LINK)).rejects.toThrow('missing wx_export_id');
  mockTool(reply({ data: { errMsg: { type: 2, title: '此内容暂时无法播放' } } }));
  await expect(getVideoUrl(LINK)).rejects.toThrow('此内容暂时无法播放');
});
