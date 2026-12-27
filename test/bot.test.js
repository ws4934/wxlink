import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterEach, beforeEach, expect, test, vi } from 'vitest';
import { cardId, shortLink } from '../bot/convert.mjs';
import { FileHelper } from '../bot/filehelper.mjs';

const CARD = {
  MsgType: 49, AppMsgType: 51, ToUserName: 'filehelper',
  Content: '&lt;?xml version="1.0"?&gt;<br/>&lt;msg&gt;&lt;appmsg&gt;&lt;finderFeed&gt;<br/>&lt;objectId&gt;14922772523523115026&lt;/objectId&gt;&lt;/finderFeed&gt;&lt;/appmsg&gt;&lt;/msg&gt;',
};

let file;
beforeEach(() => {
  file = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'bot-')), 'session.json');
});
afterEach(() => vi.unstubAllGlobals());

// 模拟微信服务器：routes 是「URL 片段 → 响应文本（数组则按次序返回）」
function mockWechat(routes) {
  const calls = [];
  vi.stubGlobal('fetch', async (url, { headers, body }) => {
    calls.push({ url: new URL(url), cookie: headers.Cookie, body: body && JSON.parse(body) });
    const key = Object.keys(routes).find((part) => String(url).includes(part));
    const value = Array.isArray(routes[key]) ? routes[key].shift() : routes[key];
    const response = new Response(typeof value === 'string' ? value : JSON.stringify(value));
    if (key === 'webwxnewloginpage?') response.headers.append('Set-Cookie', 'wxsid=S; Path=/; Secure');
    return response;
  });
  return { calls, last: (part) => calls.findLast((call) => call.url.href.includes(part)) };
}
const LOGIN = {
  '/jslogin': 'window.QRLogin.code = 200; window.QRLogin.uuid = "U1==";',
  '/mmwebwx-bin/login?': ['window.code=408;', "window.code=201;window.userAvatar = 'x';", 'window.code=200;\nwindow.redirect_uri="https://szfilehelper.weixin.qq.com/cgi-bin/mmwebwx-bin/webwxnewloginpage?ticket=T&uuid=U1&lang=zh_CN&scan=1";'],
  'webwxnewloginpage?': '<error><ret>0</ret><skey>@K</skey><wxsid>S</wxsid><wxuin>42</wxuin><pass_ticket>P%2B</pass_ticket></error>',
  webwxinit: { BaseResponse: { Ret: 0 }, User: { UserName: '@me' }, SyncKey: { Count: 2, List: [{ Key: 1, Val: 10 }, { Key: 2, Val: 20 }] } },
};
async function loggedIn(routes) {
  const wechat = mockWechat({ ...LOGIN, '/mmwebwx-bin/login?': [...LOGIN['/mmwebwx-bin/login?']], ...routes });
  const helper = new FileHelper(file);
  const uuid = await helper.createQrcode();
  const states = [await helper.waitLogin(uuid), await helper.waitLogin(uuid), await helper.waitLogin(uuid)];
  return { helper, states, ...wechat };
}

test('扫码登录，凭证存盘且只有本人可读', async () => {
  const { helper, states } = await loggedIn();
  expect(states).toEqual(['waiting', 'scanned', 'ok']);
  expect(helper.loggedIn).toBe(true);
  expect(fs.statSync(file).mode & 0o777).toBe(0o600);
  expect(new FileHelper(file).loggedIn).toBe(true);
});

test('收到卡片后回复', async () => {
  const { helper, last } = await loggedIn({
    synccheck: 'window.synccheck={retcode:"0",selector:"2"}',
    webwxsync: { BaseResponse: { Ret: 0 }, SyncKey: { Count: 1, List: [{ Key: 1, Val: 11 }] }, AddMsgList: [CARD, { ...CARD, ToUserName: '@friend' }] },
    webwxsendmsg: { BaseResponse: { Ret: 0 } },
  });
  const messages = await helper.receive();
  expect(last('synccheck').url.searchParams.get('synckey')).toBe('1_10|2_20');
  expect(messages.map(cardId)).toEqual(['14922772523523115026']);
  await helper.send('https://weixin.qq.com/sph/Abc');
  const { url, cookie, body } = last('webwxsendmsg');
  expect(url.host).toBe('szfilehelper.weixin.qq.com');
  expect(cookie).toContain('wxsid=S');
  expect(body.BaseRequest).toMatchObject({ Uin: 42, Sid: 'S', Skey: '@K' });
  expect(body.Msg).toMatchObject({ Type: 1, Content: 'https://weixin.qq.com/sph/Abc', FromUserName: '@me', ToUserName: 'filehelper' });
  await helper.receive();
  expect(last('synccheck').url.searchParams.get('synckey')).toBe('1_11');
});

test('没有新消息时不拉取；掉线后可在手机上重新确认', async () => {
  const { helper, last } = await loggedIn({
    synccheck: ['window.synccheck={retcode:"0",selector:"0"}', 'window.synccheck={retcode:"1101",selector:"0"}'],
    webwxpushloginurl: { ret: '0', uuid: 'U2' },
  });
  expect(await helper.receive()).toEqual([]);
  expect(last('webwxsync')).toBeUndefined();
  expect(helper.loggedIn).toBe(true);
  await helper.receive();
  expect(helper.loggedIn).toBe(false);
  expect(await helper.pushLogin()).toBe('U2');
});

test('普通消息不处理', () => {
  expect(cardId({ MsgType: 1, AppMsgType: 0, Content: 'https://weixin.qq.com/sph/Abc' })).toBeUndefined();
});

test('短链，以及工具没就绪时的原因', async () => {
  const tool = (available, body) => vi.stubGlobal('fetch', async (url) => Response.json(url.endsWith('/status') ? { data: { available } } : body));
  tool(true, { code: 0, data: { errCode: 0, data: { feedH5Url: 'https://weixin.qq.com/sph/Abc' } } });
  expect(await shortLink('1')).toBe('https://weixin.qq.com/sph/Abc');
  tool(false);
  await expect(shortLink('1')).rejects.toThrow('重新打开视频号');
  vi.stubGlobal('fetch', async () => { throw new TypeError('fetch failed'); });
  await expect(shortLink('1')).rejects.toThrow('没有启动');
});
