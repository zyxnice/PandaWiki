// Page for tests/share-links.test.mjs: "分享" (the overview of the external
// share links) and the dialog that creates one, opened by the button "测试：分享文档"
// as the document tree does. The requests go to the site of the test; the
// test says who is signed in with ?role= (admin or member); ?inset=170,16
// leaves the room of the sidebar and the margin of the console on the left
// and right, as the page has it in the console.
import ShareLinkDialog from '@/components/ShareLinkDialog';
import ShareLinks from '@/pages/shareLinks';
import store from '@/store';
import { setKbId, setKbList, setUser } from '@/store/slices/config';
import { writeClipboard } from '@/utils';
import { theme } from '@/themes';
import { ThemeProvider } from '@ctzhian/ui';
import { Box, Button } from '@mui/material';
import { useState } from 'react';
import { createRoot } from 'react-dom/client';
import { Provider } from 'react-redux';

// the clipboard as the page copies to it (copyText itself refuses a page
// that is not https)
(
  window as unknown as { writeClipboard: typeof writeClipboard }
).writeClipboard = writeClipboard;
import { MemoryRouter } from 'react-router-dom';

// not the clipboard of the machine
const page = window as unknown as { copied: string[] };
page.copied = [];
Object.defineProperty(navigator, 'clipboard', {
  value: { writeText: async (text: string) => void page.copied.push(text) },
});
// copyText of src/utils takes the old way on a page that is not https
document.execCommand = ((command: string) => {
  if (command === 'copy') {
    const it = document.activeElement as HTMLTextAreaElement | null;
    page.copied.push(it?.value ?? '');
  }
  return true;
}) as typeof document.execCommand;

const params = new URLSearchParams(location.search);
const role = params.get('role') || 'member';
const [left, right] = (params.get('inset') || '0,0').split(',').map(Number);
store.dispatch(setUser({ id: 'u-me', account: 'me', role } as never));
store.dispatch(setKbId('kb-1'));
store.dispatch(
  setKbList([
    { id: 'kb-1', name: '产品手册' },
    { id: 'kb-2', name: '开发文档' },
  ] as never),
);

const Share = () => {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button onClick={() => setOpen(true)}>测试：分享文档</Button>
      {open && (
        <ShareLinkDialog
          open
          kbId='kb-1'
          site='https://wiki.example.com/docs'
          node={{ id: 'node-folder', name: '使用说明' }}
          onClose={() => setOpen(false)}
        />
      )}
    </>
  );
};

createRoot(document.getElementById('root')!).render(
  <MemoryRouter>
    <Provider store={store}>
      <ThemeProvider theme={theme} defaultMode='light' storageManager={null}>
        <Box sx={{ pl: `${left}px`, pr: `${right}px` }}>
          <Share />
          <ShareLinks />
        </Box>
      </ThemeProvider>
    </Provider>
  </MemoryRouter>,
);
