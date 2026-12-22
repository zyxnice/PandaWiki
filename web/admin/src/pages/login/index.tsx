import { postApiV1UserLogin } from '@/request/User';
import { V1LoginReq } from '@/request/types';
import {
  getWecomLoginConfig,
  isWecomClient,
  postWecomLogin,
  postWecomLoginExchange,
} from '@/request/wecom';
import Bgi from '@/assets/images/login-bgi.png';
import Logo from '@/assets/images/logo.png';
import Avatar from '@/components/Avatar';
import Card from '@/components/Card';
import { useURLSearchParams } from '@/hooks';
import { Box, Button, IconButton, Stack, TextField } from '@mui/material';
import { Icon, message } from '@ctzhian/ui';
import { useEffect, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import {
  IconZhanghao,
  IconIcon_tool_close,
  IconMima,
  IconKejian,
  IconBukejian,
} from '@panda-wiki/icons';

// fixed texts for the wecom_error codes the backend sends; text from the
// URL itself is never displayed
const WECOM_ERRORS: Record<string, string> = {
  forbidden: '你没有管理后台权限，请联系管理员',
  not_provisioned: '你还没有被添加到任何知识库',
  not_member: '仅限本企业成员登录',
  expired: '登录已过期，请重新登录',
  disabled: '企业微信登录未配置',
};

// the backend answers with this code once the account has failed too
// often: every further attempt needs a solved captcha
const CAPTCHA_REQUIRED = 40029;

// the WeCom userid the backend sends with not_provisioned; anything that is
// not a userid is not displayed
const WECOM_USERID = /^[A-Za-z0-9_.@-]{1,64}$/;

type LoginBody = V1LoginReq & { captcha_token?: string };

const solveCaptcha = async (): Promise<string> => {
  const Cap = (await import('@cap.js/widget')).default;
  const cap = new Cap({
    apiEndpoint: `${window.__BASENAME__ || ''}/api/v1/user/login/captcha/`,
  });
  const solution = await cap.solve();
  return solution.token;
};

// only same-origin paths are allowed as the post-login target
const safeRedirect = (target: string | null) => {
  if (!target) return '/';
  try {
    const url = new URL(target, window.location.origin);
    if (url.origin !== window.location.origin) return '/';
    return url.pathname + url.search + url.hash;
  } catch {
    return '/';
  }
};

const Login = () => {
  const navigate = useNavigate();
  const [searchParams] = useURLSearchParams();
  const redirect = safeRedirect(searchParams.get('redirect'));
  const [account, setAccount] = useState('');
  const [password, setPassword] = useState('');
  const [see, setSee] = useState(false);
  const [loading, setLoading] = useState(false);
  const [wecomEnabled, setWecomEnabled] = useState(false);
  // shown until the config says otherwise (the backend enforces it anyway)
  const [passwordLogin, setPasswordLogin] = useState(true);
  const [wecomLoading, setWecomLoading] = useState(false);
  // set when a WeCom member signed in before being added to a knowledge base
  const [unassignedId, setUnassignedId] = useState('');
  const exchanged = useRef(false);
  const needCaptcha = useRef(false);

  useEffect(() => {
    window.CAP_CUSTOM_WASM_URL =
      window.location.origin +
      `${window.__BASENAME__ || ''}/cap@0.0.6/cap_wasm.min.js`;
  }, []);

  useEffect(() => {
    const params = new URLSearchParams(window.location.search);
    const wecomCode = params.get('wecom_code');
    const wecomError = params.get('wecom_error');
    if (wecomError) {
      message.error(WECOM_ERRORS[wecomError] || '企业微信登录失败，请稍后重试');
      const userid = params.get('wecom_userid') || '';
      if (wecomError === 'not_provisioned' && WECOM_USERID.test(userid)) {
        setUnassignedId(userid);
      }
      window.history.replaceState(null, '', window.location.pathname);
    }
    if (wecomCode && !exchanged.current) {
      exchanged.current = true;
      window.history.replaceState(null, '', window.location.pathname);
      const target = safeRedirect(sessionStorage.getItem('pw_wecom_redirect'));
      sessionStorage.removeItem('pw_wecom_redirect');
      setWecomLoading(true);
      postWecomLoginExchange({ code: wecomCode })
        .then(res => {
          localStorage.setItem('panda_wiki_token', res.token);
          message.success('登录成功');
          navigate(target);
        })
        .finally(() => setWecomLoading(false));
    }
    getWecomLoginConfig()
      .then(res => {
        setWecomEnabled(!!res?.admin_enabled);
        setPasswordLogin(res?.password_login !== false);
      })
      .catch(() => setWecomEnabled(false));
  }, []);

  const wecomLogin = () => {
    setWecomLoading(true);
    sessionStorage.setItem('pw_wecom_redirect', redirect);
    postWecomLogin({ is_app: isWecomClient() })
      .then(res => {
        window.location.href = res.url;
      })
      .catch(() => setWecomLoading(false));
  };

  const submit = async () => {
    try {
      const body: LoginBody = { account, password };
      if (needCaptcha.current) {
        try {
          body.captcha_token = await solveCaptcha();
        } catch {
          message.error('人机验证失败，请重试');
          return;
        }
      }
      const res = await postApiV1UserLogin(body);
      needCaptcha.current = false;
      localStorage.setItem('panda_wiki_token', res.token!);
      navigate(redirect);
      message.success('登录成功');
    } catch (err) {
      // the error message is shown by the request interceptor
      if ((err as { code?: number })?.code === CAPTCHA_REQUIRED) {
        needCaptcha.current = true;
      }
    } finally {
      setLoading(false);
    }
  };

  return (
    <Box
      sx={{
        width: '100vw',
        height: '100vh',
        backgroundImage: `url(${Bgi})`,
        backgroundSize: 'cover',
        backgroundPosition: 'center',
        backgroundRepeat: 'no-repeat',
      }}
    >
      <Stack
        direction='row'
        alignItems={'center'}
        justifyContent={'center'}
        sx={{
          width: '100%',
          height: '100%',
        }}
      >
        <Card
          sx={{
            mt: -3,
            p: 4,
            width: 458,
            boxShadow:
              '0px 0px 4px 0px rgba(54,59,76,0.1), 0px 20px 40px 0px rgba(54,59,76,0.1)',
            position: 'absolute',
            top: '50%',
            left: '50%',
            bgcolor: 'background.paper',
            transform: 'translate(-50%, -50%)',
          }}
        >
          <Stack alignItems={'center'}>
            <Avatar src={Logo} sx={{ width: 64, height: 64, mb: 1 }} />
            <Stack
              direction={'row'}
              alignItems={'center'}
              gap={1}
              sx={{
                fontSize: 28,
                fontWeight: 700,
                color: 'text.primary',
                mb: 4,
              }}
            >
              PandaWiki
            </Stack>
            {passwordLogin && (
              <>
                <TextField
                  value={account}
                  fullWidth
                  sx={{ mb: 4 }}
                  onChange={e => setAccount(e.target.value)}
                  placeholder='账号'
                  autoFocus
                  tabIndex={1}
                  slotProps={{
                    input: {
                      startAdornment: (
                        <IconZhanghao
                          sx={{ fontSize: 16, mr: 2, flexShrink: 0 }}
                        />
                      ),
                      endAdornment: account ? (
                        <IconButton
                          onClick={() => setAccount('')}
                          size='small'
                          tabIndex={-1}
                        >
                          <IconIcon_tool_close
                            sx={{ fontSize: 14, color: 'text.tertiary' }}
                          />
                        </IconButton>
                      ) : null,
                    },
                  }}
                />
                <TextField
                  value={password}
                  fullWidth
                  sx={{ mb: 4 }}
                  onChange={e => setPassword(e.target.value)}
                  tabIndex={2}
                  onKeyDown={e => {
                    if (e.key === 'Enter') {
                      if (!account || !password) return;
                      setLoading(true);
                      submit();
                    }
                  }}
                  placeholder='密码'
                  type={see ? 'text' : 'password'}
                  slotProps={{
                    input: {
                      startAdornment: (
                        <IconMima sx={{ fontSize: 16, mr: 2, flexShrink: 0 }} />
                      ),
                      endAdornment: password ? (
                        <Stack direction={'row'} alignItems={'center'}>
                          <IconButton
                            onClick={() => setSee(!see)}
                            size='small'
                            tabIndex={-1}
                          >
                            {see ? (
                              <IconKejian
                                sx={{ fontSize: 18, color: 'text.tertiary' }}
                              />
                            ) : (
                              <IconBukejian
                                sx={{ fontSize: 18, color: 'text.tertiary' }}
                              />
                            )}
                          </IconButton>
                          <IconButton
                            onClick={() => setPassword('')}
                            size='small'
                            tabIndex={-1}
                          >
                            <IconIcon_tool_close
                              sx={{ fontSize: 14, color: 'text.tertiary' }}
                            />
                          </IconButton>
                        </Stack>
                      ) : null,
                    },
                  }}
                />
                <Button
                  fullWidth
                  variant='contained'
                  sx={{ height: 48 }}
                  onClick={() => {
                    if (!account || !password) return;
                    setLoading(true);
                    submit();
                  }}
                  loading={loading}
                >
                  登录
                </Button>
              </>
            )}
            {wecomEnabled && (
              <Button
                fullWidth
                variant={passwordLogin ? 'outlined' : 'contained'}
                sx={{ height: 48, mt: passwordLogin ? 2 : 0 }}
                onClick={wecomLogin}
                loading={wecomLoading}
              >
                企业微信登录
              </Button>
            )}
            {unassignedId && (
              <Box
                sx={{
                  mt: 2,
                  p: 1.5,
                  fontSize: 13,
                  lineHeight: '22px',
                  borderRadius: '8px',
                  bgcolor: 'background.paper3',
                  color: 'text.secondary',
                }}
              >
                你还没有被添加到任何知识库。请把你的企业微信账号{' '}
                <Box
                  component='span'
                  sx={{ fontWeight: 'bold', color: 'text.primary' }}
                >
                  {unassignedId}
                </Box>{' '}
                发给系统管理员或知识库负责人，开通后再登录。
              </Box>
            )}
          </Stack>
        </Card>
      </Stack>
    </Box>
  );
};

export default Login;
