// Page for tests/share-link.test.mjs: the share page (/s#<token>) as the
// layout of the app shows it. '@/provider' is a stub (see the test file);
// the view, its requests, the editor and SourceFallback are the real ones.
import CopyProtection from '@/components/copyProtection';
import { StoreContext } from '@/provider';
import { ThemeStoreProvider } from '@/provider/themeStore';
import ShareLinkView from '@/views/shareLink';
import { createRoot } from 'react-dom/client';

(window as unknown as { _BASE_PATH_: string })._BASE_PATH_ = '';

createRoot(document.getElementById('root')!).render(
  <ThemeStoreProvider themeMode='light'>
    <StoreContext.Provider
      value={{
        mobile: innerWidth < 600,
        // copying with the page address, as a knowledge base may be set
        kbDetail: { settings: { copy_setting: 'append' } } as never,
      }}
    >
      <ShareLinkView />
      <CopyProtection />
    </StoreContext.Provider>
  </ThemeStoreProvider>,
);
