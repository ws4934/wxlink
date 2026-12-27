// @vitest-environment jsdom
import { expect, test } from 'vitest';
import '../extension/card.js';

const XML = `<?xml version="1.0"?>
<msg><appmsg><title>当前版本不支持展示该内容，请升级至最新版本。</title><type>51</type>
<finderFeed><objectId>14922772523523115026</objectId><objectNonceId>6582520049237796294_0_25_0_0</objectNonceId>
<feedType>4</feedType><nickname>问题君</nickname><username>v2_0600@finder</username>
<desc>为啥你跟谁都合不来？#人际关系#处世#提升自己</desc>
<mediaList><media><url>http://wxapp.tc.qq.com/251/20302/stodownload?encfilekey=x&amp;token=y</url><coverUrl>https://wxapp.tc.qq.com/251/20304/stodownload?encfilekey=c&amp;token=d</coverUrl><videoPlayDuration>169</videoPlayDuration></media></mediaList>
</finderFeed></appmsg></msg>`;
const escape = (s) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;').replace(/\n/g, '<br/>');
const garble = (s) => new TextDecoder('windows-1252').decode(new TextEncoder().encode(s));

const EXPECTED = {
  objectId: '14922772523523115026',
  nickname: '问题君',
  desc: '为啥你跟谁都合不来？#人际关系#处世#提升自己',
  duration: 169,
  coverUrl: 'https://finder.video.qq.com/251/20304/stodownload?encfilekey=c&token=d',
};

test('正常编码的卡片', () => expect(parseCard(escape(XML))).toEqual(EXPECTED));
test('被按 Windows-1252 解码的卡片', () => expect(parseCard(garble(escape(XML)))).toEqual(EXPECTED));

test('emoji 占位还原成字符', () => {
  const content = escape(XML).replace('问题君', '问<span class="emoji emoji1f60a"></span>君<span class="emoji emoji2764fe0f"></span>');
  expect(parseCard(content).nickname).toBe('问😊君❤️');
});

test('不是视频号卡片或内容残缺时返回 null', () => {
  expect(parseCard(escape('<msg><appmsg><type>5</type></appmsg></msg>'))).toBeNull();
  expect(parseCard('&lt;msg&gt;&lt;appmsg&gt;')).toBeNull();
});
