// Page for tests/reader-mcp.test.mjs: the header of the site with its real
// "连接 AI 工具", for the reader and the knowledge base given in the address.
import NodeClientLayout from '@/app/(pages)/(doc)/node/NodeClientLayout';
import Header, { WelcomeHeader } from '@/components/header';
import { ReaderMcpProvider } from '@/components/readerMcp';
import { StoreContext } from '@/provider';
import { ThemeStoreProvider } from '@/provider/themeStore';
import { Box, useMediaQuery } from '@mui/material';
import { createRoot } from 'react-dom/client';

const asked = JSON.parse(decodeURIComponent(location.hash.slice(1)) || '{}');
history.replaceState(null, '', location.pathname);

const page = window as unknown as {
  copied: string[];
  noClipboard?: boolean;
  _BASE_PATH_: string;
};
page._BASE_PATH_ = asked.basePath || '';
// not the clipboard of the machine
page.copied = [];
Object.defineProperty(navigator, 'clipboard', {
  value: {
    writeText: async (text: string) => {
      if (page.noClipboard) throw new Error('not allowed');
      page.copied.push(text);
    },
  },
});
document.execCommand = () => false;

// asked.doc: the layout of the documents, which is another one below 1200px
const Site = asked.welcome ? WelcomeHeader : Header;
const Page = () => {
  const narrow = useMediaQuery('(max-width: 1199.95px)', { noSsr: true });
  return (
    <StoreContext.Provider
      value={{
        mobile: asked.doc ? narrow : innerWidth < 600,
        authInfo: asked.authInfo,
        kbDetail: {
          base_url: asked.baseUrl,
          settings: { title: '员工手册' },
        } as never,
      }}
    >
      <Box
        sx={{
          minHeight: '100vh',
          bgcolor: 'background.default',
          color: 'text.primary',
        }}
      >
        <ReaderMcpProvider>
          {asked.doc ? <NodeClientLayout>正文</NodeClientLayout> : <Site />}
        </ReaderMcpProvider>
      </Box>
    </StoreContext.Provider>
  );
};
createRoot(document.getElementById('root')!).render(
  <ThemeStoreProvider themeMode={asked.dark ? 'dark' : 'light'}>
    <Page />
  </ThemeStoreProvider>,
);
