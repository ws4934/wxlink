// 真实 Chrome + 模拟的微信站点：抓卡片 → 查 export ID → 生成短链 → 校验 → 面板展示。
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import https from 'node:https';
import path from 'node:path';
import puppeteer from 'puppeteer-core';

const root = path.resolve(import.meta.dirname, '..');
const tmp = path.join(root, 'node_modules/.cache/e2e');
fs.rmSync(tmp, { recursive: true, force: true });
fs.mkdirSync(tmp, { recursive: true });
execFileSync('openssl', ['req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1', '-subj', '/CN=test', '-keyout', `${tmp}/key.pem`, '-out', `${tmp}/cert.pem`], { stdio: 'ignore' });

const escape = (s) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
const card = (n, nickname, desc) => ({
  MsgType: 49, AppMsgType: 51, ToUserName: 'filehelper',
  Content: escape(`<?xml version="1.0"?><msg><appmsg><finderFeed><objectId>${n}</objectId><objectNonceId>${n}99_0_25_0_0</objectNonceId><feedType>4</feedType><nickname>${nickname}</nickname><username>v2_a@finder</username><desc>${desc}</desc><mediaList><media><url>http://wxapp.tc.qq.com/251/20302/stodownload?encfilekey=${n}&amp;token=t</url></media></mediaList></finderFeed></appmsg></msg>`),
});
const sync = {
  first: [{ MsgType: 51, ToUserName: 'filehelper', Content: '' }, card(1, '问题君', '为啥你跟谁都合不来？#人际关系')],
  second: [card(2, '另一位作者', '打不开的视频')],
};

const rejected = [];
const server = https.createServer({ key: fs.readFileSync(`${tmp}/key.pem`), cert: fs.readFileSync(`${tmp}/cert.pem`) }, async (req, res) => {
  const url = new URL(req.url, `https://${req.headers.host}`);
  let body = '';
  for await (const chunk of req) body += chunk;
  const { origin, referer, cookie = '' } = req.headers;
  const json = (data) => res.setHeader('Content-Type', 'text/plain').end(JSON.stringify(data));
  const html = (text) => res.setHeader('Content-Type', 'text/html; charset=utf-8').end(text);

  if (url.pathname === '/login') return res.setHeader('Set-Cookie', 'session=ok; Secure; HttpOnly; Path=/').end('ok');
  if (url.hostname === 'filehelper.weixin.qq.com') {
    if (url.pathname.endsWith('/webwxsync')) return json({ AddMsgList: sync[url.searchParams.get('batch')] });
    return html(`<div class="page page__login page-logined"></div><script>
      window.sync = (batch) => { const x = new XMLHttpRequest(); x.open('POST', '/cgi-bin/mmwebwx-bin/webwxsync?batch=' + batch); x.send('{}'); };
    </script>`);
  }
  if (url.hostname === 'finder.video.qq.com') {
    const plain = url.searchParams.get('encfilekey') === '1' && url.searchParams.get('token') === 't';
    return res.writeHead(206, { 'Content-Range': 'bytes 0-11/1572864' }).end(plain ? '\0\0\0\x20ftypisom' : 'encrypted!!!');
  }
  const site = `https://${url.hostname}`;
  if (!cookie.includes('session=ok') || !referer?.startsWith(`${site}/`) || (req.method === 'POST' && origin !== site)) {
    rejected.push({ url: req.url, origin, referer, cookie });
    return json({ errCode: 300330, base_resp: { ret: 200003 } });
  }
  if (url.hostname === 'mp.weixin.qq.com') {
    if (url.pathname === '/') return res.writeHead(302, { Location: '/cgi-bin/home?t=home/index&token=42' }).end();
    if (url.pathname === '/cgi-bin/videosnap') return json({ base_resp: { ret: 0 }, list: ['1', '2'].map((n) => ({ nonce_id: `${n}99`, export_id: `export/${n}` })) });
    return html('home');
  }
  if (req.method !== 'POST') return res.writeHead(404).end(); // 浏览器自动请求的 favicon 等
  const data = JSON.parse(body);
  if (url.pathname.endsWith('/auth_data')) return json({ errCode: 0, data: { finderUser: { nickname: '测试号' } } });
  if (url.pathname === '/micro/content/cgi-bin/mmfinderassistant-bin/post/batch_get_feed_by_exportId') return json({ errCode: 0, data: { feedList: [{ exportId: data.exportIds[0].replace('export/', 'export/S') }] } });
  if (url.pathname.endsWith('/get_object_short_link')) return json({ errCode: 0, data: { shortUrl: `https://weixin.qq.com/sph/${data.exportId.split('/')[1]}` } });
  if (url.pathname.endsWith('/get_feed_info')) return json({ errCode: 0, data: data.shortUri === 'S1' ? { authorInfo: { nickname: '问题君' } } : { errMsg: { type: 2, title: '此内容暂时无法播放' } } });
  res.writeHead(404).end();
});
await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
const target = `127.0.0.1:${server.address().port}`;

const browser = await puppeteer.launch({
  channel: 'chrome', pipe: true, enableExtensions: true, userDataDir: `${tmp}/profile`,
  args: ['--ignore-certificate-errors', `--host-resolver-rules=${['filehelper.weixin.qq.com', 'channels.weixin.qq.com', 'mp.weixin.qq.com', 'finder.video.qq.com'].map((h) => `MAP ${h} ${target}`).join(',')}`],
});
try {
  const page = await browser.newPage();
  for (const host of ['channels', 'mp']) await page.goto(`https://${host}.weixin.qq.com/login`);

  // 传输助手先打开，插件后安装
  await page.goto('https://filehelper.weixin.qq.com/');
  const id = await browser.installExtension(path.join(root, 'extension'));
  await page.waitForFunction(() => window.__sphHooked);

  const panel = await browser.newPage();
  await panel.setViewport({ width: 380, height: 560 });
  await panel.goto(`chrome-extension://${id}/panel.html`);
  await panel.waitForFunction(() => document.querySelectorAll('#logins .ok').length === 3, { timeout: 10000 });
  assert.equal(await panel.$eval('#empty', (e) => e.hidden), false);

  await page.evaluate(() => sync('first'));
  await panel.waitForSelector('.sph.ok', { timeout: 10000 });
  assert.equal(await panel.$eval('.video.ok .text', (e) => e.textContent), '视频直链可用（1.5 MB）');
  assert.equal(await panel.$eval('.sph.ok .text', (e) => e.textContent), 'https://weixin.qq.com/sph/S1');

  // 刷新后走 manifest 注入；同一张卡片重复出现时沿用旧短链
  await page.reload();
  await page.evaluate(() => { sync('first'); sync('second'); });
  await panel.waitForSelector('.sph.bad', { timeout: 10000 });
  assert.match(await panel.$eval('.video.bad .text', (e) => e.textContent), /加密/);
  assert.match(await panel.$eval('.sph.bad .text', (e) => e.textContent), /此内容暂时无法播放/);
  assert.equal(await panel.$$eval('#cards li', (l) => l.length), 2);
  assert.deepEqual(rejected, []);

  await panel.screenshot({ path: `${tmp}/panel.png` });
  await panel.click('#clear');
  await panel.waitForFunction(() => !document.querySelector('#cards li'));
  console.log('e2e 通过，截图：', path.relative(root, `${tmp}/panel.png`));
} finally {
  await browser.close();
  server.close();
}
