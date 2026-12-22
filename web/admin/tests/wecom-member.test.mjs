// Adding a WeCom member by a userid that may come from a forged link.
// Run: pnpm test (modules are loaded through Vite, as in
// request-errors.test.mjs).
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
let vite;
let m;

before(async () => {
  vite = await createServer({
    root,
    configFile: false,
    logLevel: 'error',
    appType: 'custom',
    server: { middlewareMode: true, hmr: false, ws: false },
    optimizeDeps: { noDiscovery: true, include: [] },
  });
  m = await vite.ssrLoadModule('/src/utils/wecomMember.ts');
});

after(async () => {
  await vite?.close();
});

const params = q => new URLSearchParams(q);

test('login page: shows the userid sent with not_provisioned', () => {
  assert.equal(
    m.notProvisionedUserID(
      params('wecom_error=not_provisioned&wecom_userid=Zhang.San-1@x'),
    ),
    'Zhang.San-1@x',
  );
});

test('login page: shows nothing that is not a userid', () => {
  for (const userid of [
    '',
    '张三',
    'zhang san',
    '<b>admin</b>',
    '请联系 IT 开通',
    'a'.repeat(65),
  ]) {
    assert.equal(
      m.notProvisionedUserID(
        params({ wecom_error: 'not_provisioned', wecom_userid: userid }),
      ),
      '',
      userid,
    );
  }
  assert.equal(
    m.notProvisionedUserID(
      params('wecom_error=forbidden&wecom_userid=zhangsan'),
    ),
    '',
  );
});

test('add member: only after the name of that userid was shown', () => {
  const shown = { wecom_userid: 'zhangsan', name: '张三' };
  assert.equal(m.wecomMemberShown('zhangsan', null), false);
  assert.equal(m.wecomMemberShown('lisi', shown), false);
  assert.equal(m.wecomMemberShown(' ZhangSan ', shown), true);
});

test('add member: the confirmation names the member', () => {
  assert.equal(
    m.wecomAddedText({ wecom_userid: 'zhangsan', name: '张三' }),
    '已添加：张三（zhangsan），对方用企业微信登录后台即可',
  );
});

test('member list: WeCom name first, account next to it', () => {
  assert.deepEqual(m.memberLabel({ name: '张三', account: 'wecom:zhangsan' }), {
    primary: '张三',
    secondary: 'wecom:zhangsan',
  });
  assert.deepEqual(m.memberLabel({ name: '', account: 'admin' }), {
    primary: 'admin',
    secondary: '',
  });
});
