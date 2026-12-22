import { Box } from '@mui/material';
import { Outlet, useLocation } from 'react-router-dom';
import Header from '@/components/Header';
import Sidebar from '@/components/Sidebar';
import { pathAllowedFor } from '@/components/Sidebar/menus';
import KBCreate from '@/components/KB/KBCreate';
import CreateWikiModal from '@/components/CreateWikiModal';
import { getApiV1ModelList } from '@/request/Model';
import { getApiV1KnowledgeBaseList } from '@/request/KnowledgeBase';
import { getApiV1User } from '@/request/User';
import { useAppDispatch, useAppSelector } from '@/store';
import {
  setModelStatus,
  setModelList,
  setKbList,
  setKbId,
  setUser,
} from '@/store/slices/config';
import { ConstsUserRole } from '@/request/types';
import StartupUnavailable from '@/components/StartupUnavailable';
import { startupUnavailable } from '@/utils/startup';
import { useEffect, useState } from 'react';
import { useNavigate } from 'react-router-dom';

const useAuth = (hasAuth: boolean) => {
  const { pathname } = useLocation();
  const dispatch = useAppDispatch();
  const navigate = useNavigate();
  const kb_id = useAppSelector(state => state.config.kb_id);
  // WeCom unreachable while loading the account (503): show a retry
  const [unavailable, setUnavailable] = useState(false);
  const getModel = () => {
    return getApiV1ModelList().then(res => {
      // @ts-expect-error 类型不匹配
      const chat = res.find(it => it.type === 'chat') || null;
      // @ts-expect-error 类型不匹配
      const embedding = res.find(it => it.type === 'embedding') || null;
      // @ts-expect-error 类型不匹配
      const rerank = res.find(it => it.type === 'rerank') || null;
      const status = chat && embedding && rerank;
      dispatch(setModelStatus(status));
      dispatch(setModelList(res));
      return status;
    });
  };

  const getKbList = (id?: string) => {
    const kb_id = id || localStorage.getItem('kb_id') || '';
    return getApiV1KnowledgeBaseList().then(res => {
      dispatch(setKbList(res));
      if (res.find(item => item.id === kb_id)) {
        dispatch(setKbId(kb_id));
      } else {
        dispatch(setKbId(res[0]?.id || ''));
      }
      return res;
    });
  };

  const getUser = () => {
    return getApiV1User().then(res => {
      dispatch(setUser(res));
      return res;
    });
  };

  const initData = () => {
    setUnavailable(false);
    getUser()
      .then(user =>
        Promise.all([
          user.role === ConstsUserRole.UserRoleAdmin
            ? getModel()
            : Promise.resolve(null),
          getKbList(),
        ]).then(([modelStatus, kbList]) => {
          if (
            user.role === ConstsUserRole.UserRoleUser &&
            kbList.length === 0 &&
            pathname !== '/login'
          ) {
            navigate('401');
          }
        }),
      )
      .catch(err => {
        if (startupUnavailable(err)) setUnavailable(true);
      });
  };

  useEffect(() => {
    if (hasAuth) {
      initData();
    }
  }, [hasAuth]);

  return { unavailable, retry: initData };
};

export const MainLayout = () => {
  const { unavailable, retry } = useAuth(true);
  const { pathname } = useLocation();
  const { kb_id, kbDetail } = useAppSelector(state => state.config);
  // render a page only once the permission on the current knowledge base is
  // known and allows it: otherwise e.g. a data operator landing on "/" (the
  // document page) requests document APIs and gets permission errors before
  // the sidebar redirects to a page of their own
  const pageAllowed =
    !!kb_id &&
    kbDetail?.id === kb_id &&
    pathAllowedFor(pathname, kbDetail.perm);
  if (unavailable) return <StartupUnavailable onRetry={retry} />;
  return (
    <>
      <Box
        sx={{
          position: 'relative',
          minWidth: '900px',
          minHeight: '100vh',
          fontSize: '16px',
          bgcolor: 'background.paper2',
        }}
      >
        <Sidebar />
        <Header />
        <Box
          sx={{
            pr: 2,
            width: 'calc(100% - 170px)',
            pt: '64px',
            ml: '170px',
            color: 'text.primary',
          }}
        >
          {pageAllowed && <Outlet />}
        </Box>
      </Box>
      {/* <KBCreate /> */}
      <CreateWikiModal />
    </>
  );
};

export const NoSidebarHeaderLayout = ({
  hasAuth = false,
}: {
  hasAuth: boolean;
}) => {
  const { unavailable, retry } = useAuth(hasAuth);
  if (unavailable) return <StartupUnavailable onRetry={retry} />;
  return (
    <Box
      sx={{
        minWidth: '900px',
      }}
    >
      <Outlet />
    </Box>
  );
};
