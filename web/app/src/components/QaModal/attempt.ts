// 问答弹窗和挂件共用：一次提问（或重试）从验证到回答结束的状态。
import { CaptchaError } from '@/utils/captcha';
import { SSEHttpError } from '@/utils/fetch';

/**
 * received：收到了 message_id。服务器在发 message_id 之后才记下提问（见后端
 * usecase/chat.go；在此之前的出错，如验证、校验、限流，都不会记下），收到前
 * 出错都当作没收到，可以重试。停止或断开时浏览器取消请求，后端的请求随之取消，
 * 不会接着记下提问、调用模型：直接到后端的如此，经前台转发的（挂件，知识库地址
 * 带路径时的弹窗）由 proxy.ts 把取消转给后端。收到后出错不再重发，否则同一个
 * 问题会被问两次。
 * conversationId、nonce 也等收到后才记下：服务器没记下提问时，新会话的 id
 * 不能用于下一次。
 */
export type Attempt = {
  itemId: string;
  /** 开始的时刻（Date.now()），见 ignoresStop */
  startedAt: number;
  /** 提问请求已经发出（验证、上传都过了） */
  sent: boolean;
  /** 停止时中止验证、上传和回答流 */
  controller: AbortController;
  received: boolean;
  /** 收到的回答原文（含思考部分） */
  answer: string;
  messageId: string;
  conversationId: string;
  nonce: string;
};

export const newAttempt = (itemId: string): Attempt => ({
  itemId,
  startedAt: Date.now(),
  sent: false,
  controller: new AbortController(),
  received: false,
  answer: '',
  messageId: '',
  conversationId: '',
  nonce: '',
});

/**
 * 刚开始的一次不因点击停止：发送或重试时连点，第二下落在原处出现的停止上。
 * 不能只看 event.detail：iPhone Safari 上连点的每一下 detail 都是 1。
 */
export const STOP_GRACE = 400;

/** 这次点停止是否不算：开始后 STOP_GRACE 毫秒内，或连击的第二下起（detail > 1） */
export const ignoresStop = (attempt: Attempt | null, detail = 0) =>
  !!attempt && (detail > 1 || Date.now() - attempt.startedAt < STOP_GRACE);

/**
 * 提问没有发到服务器（或服务器还没记下它）的原因，显示在“发送失败”后面。
 * 网络错误换成中文；服务器给了原因的用它的；说不清的不写。
 */
export const unsentReason = (error: unknown): string | undefined => {
  if (error instanceof CaptchaError || error instanceof SSEHttpError)
    return error.message;
  // fetch 连不上（断网、连接被断开）
  if (error instanceof TypeError) return '网络连接失败';
  const text = (error as { message?: unknown } | null)?.message;
  return typeof text === 'string' && text ? text : undefined;
};
