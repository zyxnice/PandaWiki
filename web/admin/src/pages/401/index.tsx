import React from 'react';
import NoPermissionImg from '@/assets/images/no-permission.png';
import { closeFileSession } from '@/utils/fileSession';
import { styled, Box, Typography, Button } from '@mui/material';
import { useNavigate } from 'react-router-dom';

const StyledContainer = styled(Box)(({ theme }) => ({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  justifyContent: 'center',
  width: '100%',
  height: '100vh',
  padding: theme.spacing(4),
  gap: theme.spacing(2),
}));

const StyledImage = styled('img')(() => ({
  width: '280px',
  maxWidth: '80%',
  height: 'auto',
  userSelect: 'none',
}));

const StyledActions = styled(Box)(({ theme }) => ({
  display: 'flex',
  alignItems: 'center',
  gap: theme.spacing(2),
  marginTop: theme.spacing(2),
}));

const Index = () => {
  const navigate = useNavigate();

  return (
    <StyledContainer>
      <StyledImage src={NoPermissionImg} alt='no-permission' />
      <Typography variant='h5' fontWeight={700} textAlign='center'>
        没有权限访问
      </Typography>
      <Typography variant='body2' color='text.secondary' textAlign='center'>
        你的账号还没有被分配任何 Wiki
        站点。请联系系统管理员或该站点的负责人把你添加为成员，添加后点“重新进入”。
      </Typography>
      <StyledActions>
        <Button variant='contained' onClick={() => navigate('/')}>
          重新进入
        </Button>
        <Button
          variant='outlined'
          onClick={() => {
            closeFileSession();
            localStorage.removeItem('panda_wiki_token');
            navigate('/login');
          }}
        >
          退出登录
        </Button>
      </StyledActions>
    </StyledContainer>
  );
};

export default Index;
