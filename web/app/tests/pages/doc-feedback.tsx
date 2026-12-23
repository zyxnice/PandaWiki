// Page for tests/doc-feedback.test.mjs: the "文档反馈" dialog as the site shows
// it (inside the provider of the root layout), used with the keyboard. What
// it sends goes to stubs (see the test file).
import { ThemeStoreProvider } from '@/provider/themeStore';
import DocFeedback from '@/views/node/components/DocFeedback';
import { createRoot } from 'react-dom/client';

const sleep = (ms: number) => new Promise(r => setTimeout(r, ms));
const button = (text: string) =>
  [...document.querySelectorAll<HTMLElement>('button, [role=button]')].find(
    b => b.textContent === text,
  )!;
const dialog = () => document.querySelector('[role=dialog]');

/** what a browser does with a click of the mouse */
const mouse = (el: HTMLElement) => {
  el.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }));
  el.focus();
  el.click();
};
/** and with a key: Enter clicks the button that has the focus, Space when released */
const press = (key: string) => {
  const el = document.activeElement as HTMLElement;
  const send = (type: string) =>
    el.dispatchEvent(
      new KeyboardEvent(type, { key, bubbles: true, cancelable: true }),
    );
  const down = send('keydown');
  const free = key === ' ' ? send('keyup') : key === 'Enter' && down;
  if (free && el instanceof HTMLButtonElement) el.click();
};

const leaveAndPress = async (leave: string, key: string, after = 0) => {
  const open = button('文档反馈');
  mouse(open);
  await sleep(300);
  const opened = !!dialog();
  if (leave === '提交') mouse(button('看不懂'));
  await sleep(50);
  mouse(button(leave));
  for (let i = 0; i < 100 && document.activeElement !== open; i++)
    await sleep(10);
  const focus = document.activeElement === open;
  await sleep(after);
  press(key);
  await sleep(400);
  const result = { opened, focus, open: !!dialog() };
  if (dialog()) {
    mouse(button('取消'));
    await sleep(400);
  }
  await sleep(900);
  return result;
};

(window as unknown as { docFeedback: Promise<unknown> }).docFeedback =
  (async () => {
    const root = document.createElement('div');
    document.body.appendChild(root);
    createRoot(root).render(
      <ThemeStoreProvider themeMode='light'>
        <DocFeedback docId='doc' basePath='' />
      </ThemeStoreProvider>,
    );
    await sleep(300);
    return {
      cancelled: await leaveAndPress('取消', 'Enter'),
      cancelledSpace: await leaveAndPress('取消', ' '),
      sent: await leaveAndPress('提交', 'Enter'),
      later: await leaveAndPress('取消', 'Enter', 900),
    };
  })();
