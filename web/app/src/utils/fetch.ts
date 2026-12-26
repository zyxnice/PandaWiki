type SSECallback<T> = (data: T) => void;
type SSEErrorCallback = (error: Error) => void;
type SSECompleteCallback = () => void;

export class SSEHttpError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.name = 'SSEHttpError';
    this.status = status;
  }
}

interface SSEClientOptions {
  url: string;
  headers?: Record<string, string>;
  onOpen?: SSECompleteCallback;
  onError?: SSEErrorCallback;
  onCancel?: SSEErrorCallback;
  onComplete?: SSECompleteCallback;
  method?: string;
}

class SSEClient<T> {
  private controller: AbortController;
  private reader: ReadableStreamDefaultReader<Uint8Array> | null;
  private textDecoder: TextDecoder;
  private buffer: string;
  private timeoutId: ReturnType<typeof setTimeout> | undefined;

  constructor(private options: SSEClientOptions) {
    this.controller = new AbortController();
    this.reader = null;
    this.textDecoder = new TextDecoder();
    this.buffer = '';
  }

  public subscribe(body: BodyInit, onMessage: SSECallback<T>) {
    this.controller.abort();
    clearTimeout(this.timeoutId);
    const controller = new AbortController();
    this.controller = controller;
    // 上一次没读完的半行和解码状态不能带到这一次
    this.buffer = '';
    this.textDecoder = new TextDecoder();
    // 被下一次 subscribe 或 unsubscribe 取代后，这一次的回调都不再调用
    const live = () =>
      this.controller === controller && !controller.signal.aborted;
    const {
      url,
      headers,
      onOpen,
      onError,
      onComplete,
      method = 'POST',
    } = this.options;

    const timeoutDuration = 300000;
    const timeoutId = setTimeout(() => {
      if (!live()) return;
      this.unsubscribe();
      onError?.(new Error('Request timed out after 5 minutes'));
    }, timeoutDuration);
    this.timeoutId = timeoutId;

    const upperMethod = method.toUpperCase();
    const hasBody =
      upperMethod !== 'GET' &&
      upperMethod !== 'HEAD' &&
      body !== undefined &&
      body !== null;

    fetch(url, {
      method,
      headers: {
        Accept: 'text/event-stream',
        ...(hasBody ? { 'Content-Type': 'application/json' } : {}),
        ...headers,
      },
      body: hasBody ? body : undefined,
      signal: controller.signal,
    })
      .then(async response => {
        if (!response.ok) {
          clearTimeout(timeoutId);
          let errorMessage = `HTTP error! status: ${response.status}`;
          try {
            const body = await response.json();
            if (body?.message) errorMessage = body.message;
            else if (body?.error) errorMessage = body.error;
          } catch {}
          throw new SSEHttpError(response.status, errorMessage);
        }
        if (!response.body) {
          clearTimeout(timeoutId);
          if (live()) onError?.(new Error('No response body'));
          return;
        }

        if (!live()) return;
        onOpen?.();
        const reader = response.body.getReader();
        this.reader = reader;

        while (true) {
          const { done, value } = await reader.read();
          if (!live()) return;
          if (done) {
            clearTimeout(timeoutId);
            onComplete?.();
            break;
          }
          this.processChunk(value, data => {
            if (live()) onMessage(data);
          });
        }
      })
      .catch(error => {
        clearTimeout(timeoutId);
        if (error.name !== 'AbortError' && live()) {
          onError?.(error);
        }
      });
  }

  private processChunk(
    chunk: Uint8Array | undefined,
    callback: SSECallback<T>,
  ) {
    if (!chunk) return;

    this.buffer += this.textDecoder.decode(chunk, { stream: true });
    const lines = this.buffer.split('\n');
    let currentData = '';
    let isDataLine = false;

    for (let i = 0; i < lines.length; i++) {
      const line = lines[i].trim();
      if (line.startsWith('data: ')) {
        if (isDataLine) {
          currentData += '\n';
        }
        currentData += line.slice(6);
        isDataLine = true;
      } else if (line === '') {
        if (isDataLine) {
          try {
            const data = JSON.parse(currentData) as T;
            callback(data);
          } catch (error) {
            console.error(error);
            this.options.onError?.(new Error('Failed to parse SSE data'));
          }
          currentData = '';
          isDataLine = false;
        }
      }
    }

    this.buffer = lines[lines.length - 1];
  }

  public unsubscribe() {
    this.controller.abort();
    clearTimeout(this.timeoutId);
    if (this.reader) {
      // 刚 abort 过，cancel 会以 AbortError 拒绝（如收到 done 后断开），不用管
      this.reader.cancel().catch(() => {});
    }
    this.options.onCancel?.(new Error('Request canceled'));
  }
}

export default SSEClient;
