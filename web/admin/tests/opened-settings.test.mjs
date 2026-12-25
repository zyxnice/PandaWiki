// Run: pnpm test (needs Chrome or Chromium; CHROME_BIN picks one).
// The settings that used to be behind "专业版可用" and "商业版可用" and that
// this repository implements: what an administrator enters is what is sent,
// and values without a field here are sent back unchanged. Runs
// tests/pages/opened-settings.tsx in a real browser; what the backend and
// the visitor pages do with them is tested in backend/ and web/app.
import assert from 'node:assert/strict';
import test from 'node:test';
import { bundlePage } from './browser-page.mjs';
import { evaluateInChrome, findChrome } from './chrome.mjs';

const chrome = findChrome();
const skip = !chrome && !process.env.CI && 'no Chrome or Chromium installed';

let result;
const run = async () =>
  (result ||= evaluateInChrome(chrome, [
    // a blank page has no address the requests could be relative to
    "window.__BASENAME__ = 'http://backend'",
    await bundlePage('opened-settings.tsx'),
    'window.settings',
  ]));

/** the settings one card saved, in one request */
const savedApp = async card => {
  const { sent } = (await run())[card];
  assert.deepEqual(
    sent.map(it => `${it.method} ${it.path}`),
    ['PUT /api/v1/app'],
  );
  return sent[0].body.settings;
};
const savedAccess = async card => {
  const { sent } = (await run())[card];
  assert.equal(sent[0].path, '/api/v1/knowledge_base/detail');
  return { access: sent[0].body.access_settings, rest: sent.slice(1) };
};

test('AI 问答的免责声明', { skip }, async () => {
  const s = await savedApp('disclaimer');
  assert.deepEqual(s.disclaimer_settings, { content: '以制度原文为准' });
  assert.equal(s.title, '站点', 'the other settings are kept');
});

test(
  '网页挂件的免责声明，已存的版权信息和推荐文档不丢',
  {
    skip,
  },
  async () => {
    const s = (await savedApp('widget')).widget_bot_settings;
    assert.equal(s.disclaimer, '挂件的声明');
    assert.equal(s.copyright_info, '旧的版权文字');
    assert.equal(s.copyright_hide_enabled, true);
    assert.deepEqual(s.recommend_node_ids, ['doc']);
  },
);

test('文档贡献：没有开启登录时说明不能投稿', { skip }, async () => {
  const { open, password, enterprise } = (await run()).contributions;
  assert.match(
    open,
    /投稿必须登录：这个知识库没有开启登录[^]*请先在“访问控制”里开启登录/,
  );
  for (const page of [password, enterprise]) {
    assert.match(page, /读者登录后才能投稿/);
    assert.doesNotMatch(page, /没有开启登录/);
  }
});

test('企业微信机器人的高级配置', { skip }, async () => {
  assert.deepEqual((await savedApp('wecomBot')).wechat_app_advanced_setting, {
    text_response_enable: true,
    feedback_enable: true,
    feedback_type: ['看不懂'],
    prompt: '只用一句话回答。',
    disclaimer_content: '机器人的声明',
  });
});

test('企业微信客服的转人工关键词', { skip }, async () => {
  const s = await savedApp('wecomService');
  assert.deepEqual(s.wechat_service_contain_keywords, ['投诉']);
  assert.deepEqual(s.wechat_service_equal_keywords, ['人工']);
});

test('GitHub 登录：选择、填写、保存', { skip }, async () => {
  const { seen } = (await run()).github;
  assert.equal(seen.chosen, '密码认证');
  assert.match(
    seen.form,
    /https:\/\/wiki\.example\.com\/share\/v1\/openapi\/github\/callback/,
  );
  const { access, rest } = await savedAccess('github');
  assert.equal(access.source_type, 'github');
  assert.equal(access.enterprise_auth.enabled, true);
  assert.equal(access.simple_auth.enabled, false);
  assert.deepEqual(rest, [
    {
      method: 'POST',
      path: '/api/v1/auth/set',
      body: {
        kb_id: 'kb',
        source_type: 'github',
        client_id: 'client',
        client_secret: 'secret',
        proxy: '',
      },
    },
  ]);
  const inUse = (await run()).githubInUse.seen;
  assert.equal(inUse.chosen, 'GitHub 登录');
  assert.equal(inUse.id, 'client');
  assert.ok(inUse.member, 'the visitors who signed in');
});

test('GitHub 登录：回调地址按知识库的域名和端口显示', { skip }, async () => {
  const [https, port, none] = (await run()).githubHints.map(it => it.seen);
  const path = '/share/v1/openapi/github/callback';
  assert.ok(https.includes(`https://a.example.com${path}`), https);
  assert.ok(port.includes(`http://b.example.com:8080${path}`), port);
  // a site that listens on every domain: the backend refuses the login
  assert.ok(!none.includes(path), none);
  assert.match(none, /需要固定的域名/);
});

test('没有实现的登录方式不显示', { skip }, async () => {
  const r = await run();
  assert.deepEqual(r.github.seen.list, ['密码认证', 'GitHub 登录']);
  assert.deepEqual(r.leftOver.seen, {
    chosen: '密码认证',
    list: ['密码认证', 'GitHub 登录'],
  });
  // WeCom once the deployment has it
  assert.deepEqual(r.wecomOn.seen, {
    chosen: '企业微信登录',
    list: ['密码认证', '企业微信登录', 'GitHub 登录'],
  });
});

test('正在用的登录方式没有实现：说明原因，配置不丢', { skip }, async () => {
  const { seen } = (await run()).unavailable;
  assert.equal(seen.chosen, '钉钉登录（当前部署不支持）');
  assert.match(seen.hint, /访客现在无法登录/);
  const kept = await savedAccess('unavailable');
  assert.equal(kept.access.source_type, 'dingtalk');
  assert.equal(kept.access.enterprise_auth.enabled, true);
  assert.deepEqual(kept.rest, [], 'its credentials are not written');
  // public: the login is off, which one it was is kept
  const { access, rest } = await savedAccess('madePublic');
  assert.equal(access.enterprise_auth.enabled, false);
  assert.equal(access.source_type, 'dingtalk');
  assert.deepEqual(rest, []);
});
