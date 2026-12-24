// Page for tests/qa-modal.test.mjs: the "智能问答" window, inside the provider
// of the root layout and opened by a button like the one in the header, used
// with the keyboard. What is in the window is a stub (see the test file).
import { StoreContext } from '@/provider';
import { ThemeStoreProvider } from '@/provider/themeStore';
import QaModal from '@/components/QaModal';
import { Button } from '@mui/material';
import { useState } from 'react';
import { createRoot } from 'react-dom/client';

const sleep = (ms: number) => new Promise(r => setTimeout(r, ms));
const button = (text: string) =>
  [...document.querySelectorAll<HTMLElement>('button')].find(
    b => b.textContent === text,
  )!;
const isOpen = () => !!button('Esc');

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

const leaveAndPress = async (leave: () => void, key: string, after = 0) => {
  const open = button('打开');
  mouse(open);
  await sleep(300); // the window focuses its input after 100 ms
  const typing = document.activeElement?.tagName;
  leave();
  for (let i = 0; i < 100 && document.activeElement !== open; i++)
    await sleep(10);
  const focus = document.activeElement === open;
  await sleep(after);
  press(key);
  await sleep(500);
  const result = { typing, focus, open: isOpen() };
  if (isOpen()) {
    mouse(button('Esc'));
    await sleep(500);
  }
  await sleep(900);
  return result;
};

const Page = () => {
  const [qaModalOpen, setQaModalOpen] = useState(false);
  return (
    <StoreContext.Provider value={{ qaModalOpen, setQaModalOpen }}>
      <Button onClick={() => setQaModalOpen(true)}>打开</Button>
      <QaModal />
    </StoreContext.Provider>
  );
};

(window as unknown as { qaModal: Promise<unknown> }).qaModal = (async () => {
  const root = document.createElement('div');
  document.body.appendChild(root);
  createRoot(root).render(
    <ThemeStoreProvider themeMode='light'>
      <Page />
    </ThemeStoreProvider>,
  );
  await sleep(300);
  const clicked = () => mouse(button('Esc'));
  const pressed = (key: string) => () => {
    button('Esc').focus();
    press(key);
  };
  return {
    clicked: await leaveAndPress(clicked, 'Enter'),
    clickedSpace: await leaveAndPress(clicked, ' '),
    beside: await leaveAndPress(
      () => mouse(document.querySelector<HTMLElement>('.MuiBackdrop-root')!),
      'Enter',
    ),
    enter: await leaveAndPress(pressed('Enter'), 'Enter'),
    space: await leaveAndPress(pressed(' '), ' '),
    later: await leaveAndPress(clicked, 'Enter', 900),
    escape: await leaveAndPress(() => press('Escape'), 'Enter'),
  };
})();
