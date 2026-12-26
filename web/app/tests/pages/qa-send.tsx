// Page for tests/qa-send.test.mjs: one of the places that ask with the
// captcha, chosen by the address (#{"view":"modal"}): the "智能问答" of the
// site (modal), the one of the widget (widget) and the two searches (search,
// widgetSearch). The real Cap widget runs against the test's site.
import QaAnswer from '@/components/QaModal/AiQaContent';
import QaSearch from '@/components/QaModal/SearchDocContent';
import { StoreContext } from '@/provider';
import { ThemeStoreProvider } from '@/provider/themeStore';
import WidgetAnswer from '@/views/widget/AiQaContent';
import WidgetSearch from '@/views/widget/SearchDocContent';
import { Box } from '@mui/material';
import { useRef } from 'react';
import { createRoot } from 'react-dom/client';

const asked = JSON.parse(decodeURIComponent(location.hash.slice(1)) || '{}');
history.replaceState(null, '', location.pathname);
(window as unknown as { _BASE_PATH_: string })._BASE_PATH_ = '';

// the time limit of a captcha passes in a moment, other timers as they are
const realSetTimeout = window.setTimeout;
window.setTimeout = ((handler: TimerHandler, ms?: number, ...rest: unknown[]) =>
  realSetTimeout(
    handler,
    ms === asked.limit ? asked.fastLimit : ms,
    ...rest,
  )) as typeof window.setTimeout;

const views = {
  modal: QaAnswer,
  widget: WidgetAnswer,
  search: QaSearch,
  widgetSearch: WidgetSearch,
};

const Page = () => {
  const inputRef = useRef<HTMLInputElement | null>(null);
  const View = views[asked.view as keyof typeof views];
  return (
    <StoreContext.Provider
      value={{
        mobile: false,
        qaModalOpen: true,
        kbDetail: { settings: { title: '员工手册' } } as never,
        widget: { settings: { widget_bot_settings: {} } } as never,
      }}
    >
      <Box sx={{ height: '100vh', display: 'flex', flexDirection: 'column' }}>
        <View hotSearch={[]} placeholder='请输入问题' inputRef={inputRef} />
      </Box>
    </StoreContext.Provider>
  );
};

createRoot(document.getElementById('root')!).render(
  <ThemeStoreProvider themeMode='light'>
    <Page />
  </ThemeStoreProvider>,
);
