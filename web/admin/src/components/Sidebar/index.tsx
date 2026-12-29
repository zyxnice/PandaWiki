import Logo from '@/assets/images/logo.png';

import { Box, Button, Stack, useTheme } from '@mui/material';
import { useState, useMemo, useEffect } from 'react';
import { NavLink, useLocation, useNavigate } from 'react-router-dom';
import Avatar from '../Avatar';
import { useAppSelector } from '@/store';
import {
  MENUS,
  isMenuPath,
  isMenuShown,
  isPersonalPath,
  shownPersonalPages,
} from './menus';
import { getMCPServiceStatus } from '@/request/mcpToken';

const Sidebar = () => {
  const { pathname } = useLocation();
  const { kbDetail } = useAppSelector(state => state.config);
  const theme = useTheme();
  const navigate = useNavigate();
  // the MCP service switch (MCP_ENABLED): the entry stays hidden until known
  const [mcpEnabled, setMcpEnabled] = useState(false);
  useEffect(() => {
    getMCPServiceStatus()
      .then(res => setMcpEnabled(!!res?.enabled))
      .catch(() => setMcpEnabled(false));
  }, []);
  const menus = useMemo(() => {
    return MENUS.filter(it => isMenuShown(it, kbDetail.perm));
  }, [kbDetail]);

  useEffect(() => {
    const menu = menus.find(it => isMenuPath(it, pathname));

    if (!menu && !isPersonalPath(pathname) && menus.length > 0) {
      navigate(menus[0].value);
    }
  }, [pathname, menus]);

  return (
    <Stack
      sx={{
        width: 138,
        m: 2,
        zIndex: 999,
        p: 2,
        height: 'calc(100vh - 32px)',
        bgcolor: '#FFFFFF',
        borderRadius: '10px',
        position: 'fixed',
        top: 0,
        left: 0,
        overflow: 'auto',
      }}
    >
      <Stack
        direction={'row'}
        alignItems={'center'}
        justifyContent={'center'}
        sx={{ flexShrink: 0 }}
      >
        <Avatar src={Logo} sx={{ width: 30, height: 30 }} />
      </Stack>
      <Box
        sx={{
          fontSize: '16px',
          fontWeight: 'bold',
          color: 'text.primary',
          textAlign: 'center',
          lineHeight: '36px',
          borderBottom: `1px solid ${theme.palette.divider}`,
        }}
      >
        PandaWiki
      </Box>
      <Stack sx={{ py: 2, flexGrow: 1 }} gap={1}>
        {menus.map(it => {
          let isActive = false;
          if (it.value === '/') {
            isActive = pathname === '/';
          } else {
            isActive = pathname.includes(it.value);
          }
          if (!it.show) return null;
          const IconMenu = it.icon;
          return (
            <NavLink
              key={it.pathname}
              to={it.value}
              style={{
                zIndex: isActive ? 2 : 1,
              }}
            >
              <Button
                variant={isActive ? 'contained' : 'text'}
                color='dark'
                sx={{
                  width: '100%',
                  height: 50,
                  px: 2,
                  justifyContent: 'flex-start',
                  color: isActive ? '#FFFFFF' : 'text.primary',
                  fontWeight: isActive ? '500' : '400',
                  boxShadow: isActive
                    ? '0px 10px 25px 0px rgba(33,34,45,0.2)'
                    : 'none',
                  ':hover': {
                    boxShadow: isActive
                      ? '0px 10px 25px 0px rgba(33,34,45,0.2)'
                      : 'none',
                  },
                }}
              >
                <IconMenu
                  sx={{
                    fontSize: 14,
                    mr: 1,
                    color: isActive ? '#FFFFFF' : 'text.disabled',
                  }}
                />
                {it.label}
              </Button>
            </NavLink>
          );
        })}
      </Stack>
      <Stack gap={1} sx={{ flexShrink: 0 }}>
        {shownPersonalPages(mcpEnabled).map(it => (
          <Button
            key={it.value}
            variant={pathname.startsWith(it.value) ? 'contained' : 'outlined'}
            color='dark'
            // no icon: the label is the longest of the sidebar
            sx={{
              fontSize: 13,
              flexShrink: 0,
              fontWeight: 400,
              px: 1,
              whiteSpace: 'nowrap',
              justifyContent: 'flex-start',
              border: `1px solid ${theme.palette.divider}`,
            }}
            onClick={() => navigate(it.value)}
          >
            {it.label}
          </Button>
        ))}
      </Stack>
    </Stack>
  );
};

export default Sidebar;
