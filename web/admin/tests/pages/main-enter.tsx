// Page for tests/submit-once.test.mjs: starts src/main.tsx (with another App,
// see the test file) and presses Enter once more after a dialog was closed.
import '@/main';

const sleep = (ms: number) => new Promise(r => setTimeout(r, ms));
const button = (text: RegExp) =>
  [...document.querySelectorAll('button')].find(b =>
    text.test(b.textContent!),
  )!;
const isOpen = () => !!document.querySelector('[role=dialog]');
/** what a browser does with a click of the mouse */
const mouse = (el: HTMLElement) => {
  el.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }));
  el.focus();
  el.click();
};

(window as unknown as { mainEnter: Promise<unknown> }).mainEnter =
  (async () => {
    await sleep(300);
    const open = button(/^打开$/);
    mouse(open);
    await sleep(400);
    const opened = isOpen();
    mouse(button(/^(取消|Cancel)$/));
    for (let i = 0; i < 100 && document.activeElement !== open; i++)
      await sleep(5);
    const focus = document.activeElement === open;
    const enter = { key: 'Enter', bubbles: true, cancelable: true };
    if (open.dispatchEvent(new KeyboardEvent('keydown', enter))) open.click();
    await sleep(400);
    return { opened, focus, open: isOpen() };
  })();
