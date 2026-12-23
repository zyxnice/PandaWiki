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

const pick = (id, extra = {}) => ({
  wecom_userid: id,
  name: '成员' + id,
  departments: [],
  added: false,
  admin: false,
  ...extra,
});

test('picker: members already added or administrators cannot be picked', () => {
  assert.equal(m.notPickableReason(pick('a')), '');
  assert.equal(m.notPickableReason(pick('a', { added: true })), '已添加');
  assert.equal(m.notPickableReason(pick('a', { admin: true })), '系统管理员');
  assert.equal(m.togglePicked([], pick('a', { added: true })), null);
  assert.equal(m.togglePicked([], pick('a', { admin: true })), null);
});

test('picker: picking twice unpicks; at most 50', () => {
  const a = pick('a');
  const picked = m.togglePicked([], a);
  assert.deepEqual(
    picked.map(p => p.wecom_userid),
    ['a'],
  );
  assert.deepEqual(m.togglePicked(picked, a), []);
  const full = Array.from({ length: m.WECOM_BATCH_MAX }, (_, i) =>
    pick('m' + i),
  );
  assert.equal(m.togglePicked(full, pick('x')), null);
  // unpicking still works when full
  assert.equal(m.togglePicked(full, full[0]).length, m.WECOM_BATCH_MAX - 1);
});

test('picker: same names told apart by department and userid', () => {
  assert.equal(
    m.memberDetail({
      wecom_userid: 'zhangsan',
      departments: ['研发中心 / 前端组', '销售部'],
    }),
    '研发中心 / 前端组、销售部 · zhangsan',
  );
  assert.equal(
    m.memberDetail({ wecom_userid: 'zhangsan2', departments: [] }),
    'zhangsan2',
  );
});

test('batch: who was added and who not, and why', () => {
  const results = [
    { wecom_userid: 'a', name: '甲', success: true, message: '' },
    {
      wecom_userid: 'b',
      name: '乙',
      success: false,
      message: '该成员已经在这个知识库里',
    },
    { wecom_userid: 'c', name: '丙', success: false, message: '' },
  ];
  const { added, failed } = m.batchOutcome(results);
  assert.deepEqual(
    added.map(r => r.wecom_userid),
    ['a'],
  );
  assert.deepEqual(
    failed.map(r => r.wecom_userid),
    ['b', 'c'],
  );
  assert.equal(m.batchSummaryText(results), '已添加 1 人，2 人没有添加');
  assert.equal(
    m.batchSummaryText(results.slice(0, 1)),
    '已添加 1 人，对方用企业微信登录后台即可',
  );
  assert.equal(m.batchSummaryText(results.slice(1)), '2 人都没有添加');
  assert.equal(
    m.batchFailureText(results[1]),
    '乙（b）：该成员已经在这个知识库里',
  );
  assert.equal(m.batchFailureText(results[2]), '丙（c）：添加失败');
});

test('picker: request errors shown without the trace id', () => {
  assert.equal(
    m.requestErrorText(
      {
        message:
          '企业微信接口调用太频繁，暂时拉不到通讯录，请几分钟后再试 [trace_id: 6e96d4dc-34c9]',
      },
      'x',
    ),
    '企业微信接口调用太频繁，暂时拉不到通讯录，请几分钟后再试',
  );
  assert.equal(m.requestErrorText(undefined, '读取失败'), '读取失败');
  assert.equal(m.requestErrorText({ message: 42 }, '读取失败'), '读取失败');
});
