// 人机验证（Cap）的唯一入口：前台所有要验证的请求（提问、搜索、上传图片、
// 评论、反馈、投稿）都从这里取 token，不要在别处直接 new Cap / solve。

/** 一次验证最多等这么久（毫秒）：网络差时取题目或交答案的请求可能一直不返回 */
export const CAPTCHA_TIMEOUT = 15_000;

/**
 * 验证没有拿到 token。reason：timeout 超时，failed 出错（取题、交答案失败等），
 * aborted 调用方中止（如点了停止），这时不用再提示。
 */
export class CaptchaError extends Error {
  reason: 'timeout' | 'failed' | 'aborted';
  constructor(reason: CaptchaError['reason']) {
    super(
      { timeout: '人机验证超时', failed: '人机验证失败', aborted: '已取消' }[
        reason
      ],
    );
    this.name = 'CaptchaError';
    this.reason = reason;
  }
}

export const isCaptchaAborted = (error: unknown) =>
  error instanceof CaptchaError && error.reason === 'aborted';

// 验证组件取题、交答案都经过 window.CAP_CUSTOM_FETCH（只有它用，不影响
// window.fetch）。每次验证用自己的假地址前缀 pw-cap:<序号>/，这里据此换回真地址，
// 并带上这一次的取消信号：超时或停止时请求随之中断，不会一直占着连接
// （HTTP/1.1 下同一站点只有 6 个）。
const CAP_PREFIX = /^pw-cap:(\d+)\/(challenge|redeem)$/;
const solving = new Map<string, { endpoint: string; signal: AbortSignal }>();
let solveCount = 0;

// 组件只请求 apiEndpoint 后接 challenge、redeem，而 apiEndpoint 都是这里给的
// 前缀，别的地址不会来；万一来了也不发
const capFetch = (input: RequestInfo | URL, init?: RequestInit) => {
  const found = typeof input === 'string' && input.match(CAP_PREFIX);
  const one = found && solving.get(found[1]);
  // 这一次已经结束（超时、停止）：组件后面的请求不再发出
  if (!found || !one || one.signal.aborted)
    return Promise.reject(new DOMException('已取消', 'AbortError'));
  return fetch(one.endpoint + found[2], { ...init, signal: one.signal });
};

const solve = async (basePath: string, signal: AbortSignal) => {
  const w = window as Window & {
    CAP_CUSTOM_WASM_URL?: string;
    CAP_CUSTOM_FETCH?: typeof fetch;
  };
  // 用本站的 wasm，不从公共 CDN 取；组件加载时就看这个值，要先设
  w.CAP_CUSTOM_WASM_URL =
    window.location.origin + `${basePath}/cap@0.0.6/cap_wasm.min.js`;
  w.CAP_CUSTOM_FETCH = capFetch as typeof fetch;
  const Cap = (await import('@cap.js/widget')).default;
  if (signal.aborted) return;
  const id = String(++solveCount);
  solving.set(id, { endpoint: `${basePath}/share/v1/captcha/`, signal });
  const cap = new Cap({ apiEndpoint: `pw-cap:${id}/` });
  try {
    return (await cap.solve())?.token;
  } finally {
    solving.delete(id);
    // 组件每次都新挂一个隐藏元素，用完拿掉
    cap.widget?.remove();
  }
};

/** 一次验证，带时间上限和中止；超时或中止时连同进行中的请求一起取消 */
const solveOnce = (basePath: string, signal?: AbortSignal) =>
  new Promise<string>((resolve, reject) => {
    if (signal?.aborted) return reject(new CaptchaError('aborted'));
    const controller = new AbortController();
    const cleanup = () => {
      clearTimeout(timer);
      signal?.removeEventListener('abort', onAbort);
      controller.abort();
    };
    const fail = (reason: CaptchaError['reason']) => {
      cleanup();
      reject(new CaptchaError(reason));
    };
    const onAbort = () => fail('aborted');
    const timer = setTimeout(() => fail('timeout'), CAPTCHA_TIMEOUT);
    signal?.addEventListener('abort', onAbort);
    solve(basePath, controller.signal).then(
      token => {
        cleanup();
        if (token) resolve(token);
        else reject(new CaptchaError('failed'));
      },
      () => fail('failed'),
    );
  });

/**
 * 做一次人机验证，返回 token。每次最多等 CAPTCHA_TIMEOUT；超时或出错自动再试
 * 一次，仍不行就以 CaptchaError 拒绝。signal 中止时立即以 reason 为 aborted
 * 的 CaptchaError 拒绝，之后验证即使完成也不会给出 token。
 * 每个 token 只能用一次：每个请求各取一个。
 */
export async function getCaptchaToken(
  basePath: string,
  { signal }: { signal?: AbortSignal } = {},
): Promise<string> {
  try {
    return await solveOnce(basePath, signal);
  } catch (error) {
    if (isCaptchaAborted(error)) throw error;
    return solveOnce(basePath, signal);
  }
}
