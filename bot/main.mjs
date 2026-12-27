// 转发视频号卡片到「文件传输助手」，自动在聊天里回复短链。
import http from 'node:http';
import { setTimeout as sleep } from 'node:timers/promises';
import { cardId, shortLink } from './convert.mjs';
import { FileHelper } from './filehelper.mjs';

const helper = new FileHelper(process.env.SESSION ?? 'session.json');
const log = (...args) => console.log(new Date().toLocaleString('zh-CN', { hour12: false }), ...args);
let uuid;
let hint = '正在启动…';
let pushed = false;
const READY = '已登录。在手机上把视频号视频转发到「文件传输助手」就会收到链接，这个页面可以关掉。';

// 登录页：显示二维码和当前状态
http
  .createServer((_req, res) => {
    const qrcode = helper.loggedIn || !uuid ? '' : `<img src="https://login.weixin.qq.com/qrcode/${uuid}" alt="登录二维码" width="260" height="260">`;
    res.setHeader('Content-Type', 'text/html; charset=utf-8');
    res.end(`<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta http-equiv="refresh" content="3"><title>文件传输助手</title>
<style>:root{color-scheme:light dark}body{min-height:90vh;display:grid;place-content:center;justify-items:center;gap:20px;font:16px/1.6 system-ui,sans-serif}img{border-radius:12px;background:#fff}p{margin:0}</style>
${qrcode}<p>${hint}</p></html>`);
  })
  .listen(3100);

async function login() {
  // 掉线后先试一次手机上直接确认，没确认再出二维码，避免反复弹窗
  uuid = pushed ? undefined : await helper.pushLogin().catch(() => undefined);
  pushed = true;
  hint = '请在手机上确认登录';
  if (!uuid) {
    uuid = await helper.createQrcode();
    hint = '用手机微信扫码登录';
  }
  log(hint);
  for (;;) {
    const state = await helper.waitLogin(uuid);
    if (state === 'scanned') hint = '已扫码，请在手机上点「登录」';
    if (state === 'expired') return;
    if (state === 'ok') break;
  }
  pushed = false;
  log('已登录');
}

async function reply(objectId) {
  const text = await shortLink(objectId).catch((error) => `转换失败：${error.message}`);
  await helper.send(text);
  log(objectId, '→', text);
}

for (;;) {
  try {
    if (!helper.loggedIn) {
      await login();
      continue;
    }
    hint = READY;
    for (const message of await helper.receive()) {
      const objectId = cardId(message);
      if (objectId) await reply(objectId).catch((error) => log(objectId, '回复失败：', error.message));
    }
    await sleep(1000);
  } catch (error) {
    log('出错，5 秒后重试：', error.message);
    await sleep(5000);
  }
}
