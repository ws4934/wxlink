// 网页版「文件传输助手」的最小客户端：扫码登录、收消息、发文字。
import fs from 'node:fs';

const APPID = 'wx_webfilehelper';
const HEADERS = {
  'User-Agent': 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36',
  'Accept-Language': 'zh-CN,zh;q=0.9',
  mmweb_appid: APPID,
};
const pick = (text, pattern) => text.match(pattern)?.[1];

export class FileHelper {
  #file;
  #state; // 登录凭证，只写进 #file，不打印

  constructor(file) {
    this.#file = file;
    this.#state = fs.existsSync(file) ? JSON.parse(fs.readFileSync(file, 'utf8')) : { host: 'szfilehelper.weixin.qq.com', cookies: {} };
  }

  get loggedIn() {
    return !!this.#state.skey;
  }

  // 登录域名和入口域名一一对应，与官方网页一致
  get #login() {
    return this.#state.host.startsWith('sz') ? 'https://login.wx2.qq.com' : 'https://login.wx.qq.com';
  }

  #save() {
    fs.writeFileSync(this.#file, JSON.stringify(this.#state), { mode: 0o600 });
  }

  async #request(url, { params, body, timeout = 20000 } = {}) {
    const response = await fetch(params ? `${url}?${new URLSearchParams(params)}` : url, {
      method: body ? 'POST' : 'GET',
      headers: {
        ...HEADERS,
        Cookie: Object.entries(this.#state.cookies).map(([name, value]) => `${name}=${value}`).join('; '),
        ...(body && { 'Content-Type': 'application/json;charset=UTF-8' }),
      },
      body: body && JSON.stringify(body),
      signal: AbortSignal.timeout(timeout),
    });
    for (const cookie of response.headers.getSetCookie()) {
      const [, name, value] = cookie.match(/^([^=]+)=([^;]*)/);
      this.#state.cookies[name] = value;
    }
    return response.text();
  }

  #cgi(name, options) {
    return this.#request(`https://${this.#state.host}/cgi-bin/mmwebwx-bin/${name}`, options);
  }

  #baseRequest() {
    const { uin, sid, skey } = this.#state;
    return { Uin: Number(uin), Sid: sid, Skey: skey, DeviceID: `e${Date.now()}` };
  }

  /** 新的登录二维码 uuid，图片在 https://login.weixin.qq.com/qrcode/<uuid> */
  async createQrcode() {
    const redirect_uri = `https://${this.#state.host}/cgi-bin/mmwebwx-bin/webwxnewloginpage`;
    const text = await this.#request(`${this.#login}/jslogin`, { params: { appid: APPID, redirect_uri, fun: 'new', lang: 'zh_CN', _: Date.now() } });
    const uuid = pick(text, /QRLogin\.uuid\s*=\s*"([^"]+)"/);
    if (!uuid) throw new Error('获取二维码失败');
    return uuid;
  }

  /** 登录过的账号掉线后，直接在手机上弹出确认，不用再扫码；不可用时返回 undefined */
  async pushLogin() {
    if (!this.#state.uin) return undefined;
    const text = await this.#cgi('webwxpushloginurl', { params: { uin: this.#state.uin, appid: APPID } });
    return pick(text, /"uuid"\s*:\s*"([^"]+)"/);
  }

  /** 等待扫码：'waiting' | 'scanned' | 'expired' | 'ok' */
  async waitLogin(uuid) {
    const text = await this.#request(`${this.#login}/cgi-bin/mmwebwx-bin/login`, {
      params: { loginicon: true, uuid, tip: 1, r: ~Math.floor(Date.now() / 1000), _: Date.now(), appid: APPID },
      timeout: 40000,
    });
    const code = pick(text, /window\.code\s*=\s*(\d+)/);
    if (code === '408') return 'waiting';
    if (code === '201') return 'scanned';
    if (code !== '200') return 'expired';
    await this.#completeLogin(new URL(pick(text, /redirect_uri\s*=\s*"([^"]+)"/)));
    return 'ok';
  }

  async #completeLogin(redirect) {
    this.#state.host = redirect.host;
    const xml = await this.#cgi('webwxnewloginpage', { params: { ...Object.fromEntries(redirect.searchParams), fun: 'new', version: 'v2' } });
    const tag = (name) => pick(xml, new RegExp(`<${name}>(.*?)</${name}>`));
    if (!tag('skey')) throw new Error(`登录失败：${tag('message') || '没有返回凭证'}`);
    Object.assign(this.#state, { skey: tag('skey'), sid: tag('wxsid'), uin: tag('wxuin'), passTicket: tag('pass_ticket') });

    const init = JSON.parse(await this.#cgi(`webwxinit?${new URLSearchParams({ r: ~Date.now(), lang: 'zh_CN', pass_ticket: this.#state.passTicket })}`, {
      body: { BaseRequest: this.#baseRequest() },
    }));
    if (init.BaseResponse.Ret !== 0) throw new Error(`初始化失败（${init.BaseResponse.Ret}）`);
    Object.assign(this.#state, { userName: init.User.UserName, syncKey: init.SyncKey });
    this.#save();
  }

  #logout() {
    delete this.#state.skey;
    this.#save();
  }

  /** 等到有新消息或超时（约 25 秒），返回新消息；掉线时 loggedIn 变为 false */
  async receive() {
    const { uin, sid, skey, passTicket, syncKey } = this.#state;
    const check = await this.#cgi('synccheck', {
      params: {
        r: Date.now(), skey, sid, uin, deviceid: `e${Date.now()}`, mmweb_appid: APPID,
        synckey: syncKey.List.map(({ Key, Val }) => `${Key}_${Val}`).join('|'),
      },
      timeout: 40000,
    });
    if (pick(check, /retcode\s*:\s*"?(\d+)/) !== '0') {
      this.#logout();
      return [];
    }
    if (pick(check, /selector\s*:\s*"?(\d+)/) === '0') return [];

    const data = JSON.parse(await this.#cgi(`webwxsync?${new URLSearchParams({ sid, skey, pass_ticket: passTicket })}`, {
      body: { BaseRequest: this.#baseRequest(), SyncKey: syncKey, rr: ~Date.now() },
    }));
    if (data.BaseResponse.Ret !== 0) {
      this.#logout();
      return [];
    }
    if (data.SyncKey.Count) this.#state.syncKey = data.SyncKey;
    this.#save();
    return data.AddMsgList.filter((message) => message.ToUserName === 'filehelper');
  }

  async send(text) {
    const id = `${Date.now()}${Math.floor(Math.random() * 1000)}`;
    const { BaseResponse } = JSON.parse(await this.#cgi(`webwxsendmsg?${new URLSearchParams({ lang: 'zh_CN', pass_ticket: this.#state.passTicket })}`, {
      body: {
        BaseRequest: this.#baseRequest(),
        Msg: { Type: 1, Content: text, FromUserName: this.#state.userName, ToUserName: 'filehelper', LocalID: id, ClientMsgId: id },
        Scene: 0,
      },
    }));
    if (BaseResponse.Ret !== 0) throw new Error(`发送失败（${BaseResponse.Ret}）`);
  }
}
