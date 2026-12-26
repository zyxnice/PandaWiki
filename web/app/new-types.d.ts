/// <reference types="@panda-wiki/themes/types" />

declare module '@cap.js/widget' {
  interface CapOptions {
    apiEndpoint: string;
  }

  class Cap {
    constructor(options: CapOptions);
    solve(): Promise<{ token: string }>;
    /** 组件挂在页面上的隐藏元素 */
    readonly widget?: HTMLElement;
  }

  export default Cap;
}

declare global {
  interface Window {
    _BASE_PATH_?: string;
  }
}

export {};
