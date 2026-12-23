import { useFileSession } from '@/hooks';
import router from '@/router';
import { useAppDispatch } from '@/store';
import { theme } from '@/themes';
import { ThemeProvider } from '@ctzhian/ui';
import { useEffect } from 'react';
import { useLocation, useRoutes } from 'react-router-dom';

import { fetchLicense } from './request/license';

import { setLicense } from './store/slices/config';

import '@ctzhian/tiptap/dist/index.css';

function App() {
  const location = useLocation();
  const { pathname } = location;
  const dispatch = useAppDispatch();
  const routerView = useRoutes(router);
  const loginPage = pathname.includes('/login');
  const onlyAllowShareApi = loginPage;

  const token = localStorage.getItem('panda_wiki_token') || '';
  const fileSessionReady = useFileSession(token);

  useEffect(() => {
    if (token) {
      fetchLicense().then(res => {
        if (res) dispatch(setLicense(res));
      });
    }
  }, [token]);

  if (!token && !onlyAllowShareApi) {
    window.location.href = window.__BASENAME__ + '/login';
    return null;
  }

  return (
    <ThemeProvider theme={theme} defaultMode='light' storageManager={null}>
      {fileSessionReady || loginPage ? routerView : null}
    </ThemeProvider>
  );
}

export default App;
