// Page for tests/mcp-reader.test.mjs: "MCP 设置" with both of its cards. The
// requests go to the site of the test.
import CardMCP from '@/pages/setting/component/CardMCP';
import CardReaderMCP from '@/pages/setting/component/CardReaderMCP';
import store from '@/store';
import { setKbId } from '@/store/slices/config';
import { theme } from '@/themes';
import { ThemeProvider } from '@ctzhian/ui';
import { createRoot } from 'react-dom/client';
import { Provider } from 'react-redux';
import { MemoryRouter } from 'react-router-dom';

// not the clipboard of the machine
const page = window as unknown as { copied: string[] };
page.copied = [];
Object.defineProperty(navigator, 'clipboard', {
  value: { writeText: async (text: string) => void page.copied.push(text) },
});

store.dispatch(setKbId('kb-1'));
createRoot(document.getElementById('root')!).render(
  <MemoryRouter>
    <Provider store={store}>
      <ThemeProvider theme={theme} defaultMode='light' storageManager={null}>
        <CardMCP />
        <CardReaderMCP />
      </ThemeProvider>
    </Provider>
  </MemoryRouter>,
);
