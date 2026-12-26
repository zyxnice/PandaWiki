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

const solve = async (basePath: string) => {
  // 用本站的 wasm，不从公共 CDN 取；组件加载时就看这个值，要先设
  (window as Window & { CAP_CUSTOM_WASM_URL?: string }).CAP_CUSTOM_WASM_URL =
    window.location.origin + `${basePath}/cap@0.0.6/cap_wasm.min.js`;
  const Cap = (await import('@cap.js/widget')).default;
  const cap = new Cap({ apiEndpoint: `${basePath}/share/v1/captcha/` });
  return (await cap.solve())?.token;
};

/** 一次验证，带时间上限和中止；超时或中止后还在进行的验证照样会完成，结果丢弃 */
const solveOnce = (basePath: string, signal?: AbortSignal) =>
  new Promise<string>((resolve, reject) => {
    if (signal?.aborted) return reject(new CaptchaError('aborted'));
    const cleanup = () => {
      clearTimeout(timer);
      signal?.removeEventListener('abort', onAbort);
    };
    const fail = (reason: CaptchaError['reason']) => {
      cleanup();
      reject(new CaptchaError(reason));
    };
    const onAbort = () => fail('aborted');
    const timer = setTimeout(() => fail('timeout'), CAPTCHA_TIMEOUT);
    signal?.addEventListener('abort', onAbort);
    solve(basePath).then(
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
