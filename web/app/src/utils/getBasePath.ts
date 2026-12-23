// 后端按同样的算法判断哪些请求可以带标记，修改时同时改
// backend/repo/pg/caddy_proxy_mark.go 的 frontEndBasePath。
export const getBasePath = (path: string) => {
  if (!path) return '';
  let basePath = '';
  try {
    const u = new URL(path);
    basePath = u.pathname.replace(/\/$/, '');
  } catch {
    basePath = path.startsWith('/') ? path : `/${path}`;
  }
  return basePath;
};
