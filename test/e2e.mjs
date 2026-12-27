// 真实 Chrome + 模拟的传输助手、转换工具和第三方解析服务。
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import https from 'node:https';
import path from 'node:path';
import puppeteer from 'puppeteer-core';

const root = path.resolve(import.meta.dirname, '..');
const tmp = path.join(root, 'node_modules/.cache/e2e');
fs.rmSync(tmp, { recursive: true, force: true });
fs.mkdirSync(tmp, { recursive: true });
execFileSync('openssl', ['req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1', '-subj', '/CN=test', '-keyout', `${tmp}/key.pem`, '-out', `${tmp}/cert.pem`], { stdio: 'ignore' });

const escape = (s) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
const card = (id, nickname, desc) => ({
  MsgType: 49, AppMsgType: 51, ToUserName: 'filehelper',
  Content: escape(`<?xml version="1.0"?><msg><appmsg><finderFeed><objectId>${id}</objectId><nickname>${nickname}</nickname><desc>${desc}</desc></finderFeed></appmsg></msg>`),
});
const sync = {
  first: [{ MsgType: 51, ToUserName: 'filehelper', Content: '' }, card('14922772523523115026', '问题君', '你一定要有“收拾”别人的能力#人际关系')],
  second: [card('2', '另一位作者', '解析不了的视频')],
};

const json = (res, data) => res.setHeader('Content-Type', 'application/json').end(JSON.stringify(data));
const sites = https.createServer({ key: fs.readFileSync(`${tmp}/key.pem`), cert: fs.readFileSync(`${tmp}/cert.pem`) }, async (req, res) => {
  const url = new URL(req.url, `https://${req.headers.host}`);
  if (url.pathname === '/api/fetch_video_profile') {
    let body = '';
    for await (const chunk of req) body += chunk;
    const code = JSON.parse(body).url.split('/').pop();
    return json(res, code === 'S2' ? { error: 'missing wx_export_id' } : { data: { feedInfo: { videoUrl: `https://finder.video.qq.com/${code}` } } });
  }
  if (url.pathname.endsWith('/webwxsync')) return json(res, { AddMsgList: sync[url.searchParams.get('batch')] });
  res.setHeader('Content-Type', 'text/html; charset=utf-8').end(`<div class="page page__login page-logined"></div><script>
    window.sync = (batch) => { const x = new XMLHttpRequest(); x.open('POST', '/cgi-bin/mmwebwx-bin/webwxsync?batch=' + batch); x.send('{}'); };
  </script>`);
});
await new Promise((resolve) => sites.listen(0, '127.0.0.1', resolve));

let shareCalls = 0;
const tool = http.createServer((req, res) => {
  const url = new URL(req.url, 'http://127.0.0.1');
  if (url.pathname === '/api/channels/status') return json(res, { code: 0, data: { available: true } });
  const oid = url.searchParams.get('oid');
  if (url.pathname === '/api/channels/feed/profile') {
    const media = [{ url: `https://finder.video.qq.com/${oid}`, urlToken: '?token=t', decodeKey: '7' }];
    return json(res, { code: 0, data: oid === '2' ? { errCode: 1011, errMsg: '作品已删除' } : { errCode: 0, data: { object: { objectDesc: { media } } } } });
  }
  shareCalls++;
  json(res, { code: 0, data: { errCode: 0, data: { feedH5Url: `https://weixin.qq.com/sph/S${oid}` } } });
});
// 工具端口映射到空闲端口，不和真正在运行的工具冲突；先占好端口号，之后再启动
const freePort = await new Promise((resolve) => {
  const probe = http.createServer().listen(0, '127.0.0.1', () => {
    const { port } = probe.address();
    probe.close(() => resolve(port));
  });
});
const startTool = () => new Promise((resolve, reject) => tool.once('error', reject).listen(freePort, '127.0.0.1', resolve));

const target = `127.0.0.1:${sites.address().port}`;
const browser = await puppeteer.launch({
  channel: 'chrome', pipe: true, enableExtensions: true, userDataDir: `${tmp}/profile`,
  args: ['--ignore-certificate-errors', `--host-resolver-rules=MAP filehelper.weixin.qq.com ${target},MAP sph.allconning.com ${target},MAP 127.0.0.1:2022 127.0.0.1:${freePort}`],
});
try {
  // 传输助手先打开，插件后安装；转换工具还没启动
  const page = await browser.newPage();
  await page.goto('https://filehelper.weixin.qq.com/');
  const id = await browser.installExtension(path.join(root, 'extension'));
  await page.waitForFunction(() => window.__sphHooked);
  await browser.defaultBrowserContext().overridePermissions(`chrome-extension://${id}`, ['clipboard-read', 'clipboard-write']);

  const panel = await browser.newPage();
  await panel.setViewport({ width: 380, height: 480 });
  await panel.goto(`chrome-extension://${id}/panel.html`);
  const text = (selector) => panel.$eval(selector, (e) => e.textContent);
  await panel.waitForSelector('#states .bad');
  assert.equal(await text('#states'), '文件传输助手已登录转换工具未启动');
  await page.evaluate(() => sync('first'));
  await panel.waitForSelector('.result.bad');
  assert.equal(await text('.result.bad .text'), '转换工具没有启动');

  // 启动工具后点重试
  await startTool();
  await panel.click('#refresh');
  await panel.waitForFunction(() => document.querySelectorAll('#states .ok').length === 2);
  await panel.click('.retry');
  await panel.waitForSelector('.result.ok');
  await panel.bringToFront();
  for (const [button, expected] of [
    ['.copy-link', 'https://weixin.qq.com/sph/S14922772523523115026'],
    ['.copy-public', 'https://finder.video.qq.com/S14922772523523115026'],
    ['.copy-video', 'http://127.0.0.1:2022/play?url=https%3A%2F%2Ffinder.video.qq.com%2F14922772523523115026%3Ftoken%3Dt&key=7'],
  ]) {
    await panel.click(button);
    await panel.waitForFunction((b) => document.querySelector(b).textContent === '已复制', {}, button);
    assert.equal(await panel.evaluate(() => navigator.clipboard.readText()), expected);
  }

  // 刷新后走 manifest 注入；同一视频再次转发沿用旧短链
  await page.reload();
  await page.evaluate(() => { sync('first'); sync('second'); });
  await panel.waitForFunction(() => document.querySelector('.result.bad') && document.querySelector('.result.ok'));
  assert.match(await text('.result.bad .text'), /作品已删除/);
  await panel.click('.result.bad .copy-public');
  await panel.waitForFunction(() => document.querySelector('.result.bad .text').textContent.includes('missing wx_export_id'));
  assert.equal((await panel.$$('#cards li')).length, 2);
  assert.equal(shareCalls, 2);
  await panel.screenshot({ path: `${tmp}/panel.png` });
  console.log('e2e 通过');
} finally {
  await browser.close();
  sites.close();
  tool.close();
}
