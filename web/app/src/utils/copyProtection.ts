/**
 * Copy protection for document bodies and AI answers (kept free of imports so
 * tests can load the file on its own).
 *
 * Only elements marked with COPY_PROTECTED_ATTR are protected; inputs,
 * textareas and editable areas (comment box, question box, the hidden
 * textarea used by copyText) are never touched, so visitors can always copy
 * what they typed themselves.
 *
 * This only makes copying harder: screenshots, photos, developer tools,
 * disabling scripts and printing are not stopped.
 */

export const COPY_PROTECTED_ATTR = 'data-copy-protected';

/**
 * Copy button of a read-only code block in the document body
 * (@ctzhian/tiptap ReadonlyCodeBlock: toolbar > hover group > button).
 */
export const CODE_BLOCK_COPY_BUTTON =
  '.codeblock-toolbar > .MuiStack-root > .MuiStack-root';

/** none: no restriction; append: copy with the page address; disabled: no copy. */
export type CopyMode = 'none' | 'append' | 'disabled';

/** The web app copy setting; a missing or unknown value is no restriction. */
export function copyMode(setting?: string | null): CopyMode {
  if (setting === 'append') return 'append';
  if (setting === 'disabled') return 'disabled';
  return 'none';
}

/**
 * The page address named as the source of copied content. On the share page
 * (/s, also under a base path) what follows # is the token of the link:
 * whoever is given the copied text must not get the link with it. Other
 * pages keep the address as it is.
 */
export function copySourceHref(href: string): string {
  try {
    const url = new URL(href);
    if (/(^|\/)s\/?$/.test(url.pathname)) {
      url.hash = '';
      return url.toString();
    }
  } catch {
    // not an address: as it is
  }
  return href;
}

/** Text appended to copied content in append mode. */
export function copySourceSuffix(href: string): string {
  return `\n\n-----------------------------------------\n内容来自 ${href}`;
}

/** What a copy button should put on the clipboard, or null when copying is disabled. */
export function copyPayload(
  text: string,
  mode: CopyMode,
  href: string,
): string | null {
  if (mode === 'disabled') return null;
  if (mode === 'append') return text + copySourceSuffix(href);
  return text;
}

function escapeHtml(text: string): string {
  return text
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

type NodeLike = {
  nodeType?: number;
  parentElement?: ElementLike | null;
};

type ElementLike = NodeLike & {
  tagName?: string;
  isContentEditable?: boolean;
  closest?: (selector: string) => ElementLike | null;
  querySelector?: (selector: string) => { textContent?: string | null } | null;
};

/** Inputs, textareas, selects and editable areas: the visitor's own text. */
export function isEditableTarget(target?: unknown): boolean {
  let node = target as ElementLike | null | undefined;
  // a text node: look at its element
  if (node && node.nodeType === 3) node = node.parentElement;
  if (!node) return false;
  const tag = (node.tagName || '').toUpperCase();
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true;
  return node.isContentEditable === true;
}

type RangeLike = {
  intersectsNode: (node: never) => boolean;
  cloneContents?: () => unknown;
};

type SelectionLike = {
  rangeCount: number;
  isCollapsed?: boolean;
  getRangeAt: (index: number) => RangeLike;
  toString: () => string;
};

/** Whether any selected range overlaps a protected element. */
export function selectionTouchesProtected(
  selection: SelectionLike | null | undefined,
  protectedElements: ArrayLike<unknown>,
): boolean {
  if (!selection || selection.rangeCount === 0 || selection.isCollapsed) {
    return false;
  }
  for (let i = 0; i < selection.rangeCount; i += 1) {
    const range = selection.getRangeAt(i);
    for (let j = 0; j < protectedElements.length; j += 1) {
      if (range.intersectsNode(protectedElements[j] as never)) return true;
    }
  }
  return false;
}

type ClipboardEventLike = {
  target?: unknown;
  clipboardData?: {
    setData: (format: string, data: string) => void;
  } | null;
  preventDefault: () => void;
  stopImmediatePropagation: () => void;
};

type DocumentLike = {
  getSelection: () => SelectionLike | null;
  querySelectorAll: (selector: string) => ArrayLike<unknown>;
  createElement: (tag: 'div') => {
    appendChild: (child: never) => unknown;
    innerHTML: string;
  };
};

export type ClipboardResult = 'ignored' | 'blocked' | 'appended';

/**
 * Handles a copy or cut event (listen in the capture phase on window, so it
 * runs before the read-only editor writes its own clipboard data).
 *
 * The event is left alone when there is no restriction, when it comes from
 * the visitor's own input, or when the selection does not reach a protected
 * element. Otherwise it is stopped: disabled copies nothing, append puts the
 * selection plus the page address on the clipboard.
 */
export function handleClipboardEvent(
  event: ClipboardEventLike,
  mode: CopyMode,
  href: string,
  doc: DocumentLike,
): ClipboardResult {
  if (mode === 'none') return 'ignored';
  if (isEditableTarget(event.target)) return 'ignored';
  const selection = doc.getSelection();
  const protectedElements = doc.querySelectorAll(`[${COPY_PROTECTED_ATTR}]`);
  if (!selectionTouchesProtected(selection, protectedElements)) {
    return 'ignored';
  }
  event.preventDefault();
  event.stopImmediatePropagation();
  if (mode === 'disabled' || !selection) return 'blocked';

  const suffix = copySourceSuffix(href);
  const box = doc.createElement('div');
  for (let i = 0; i < selection.rangeCount; i += 1) {
    const fragment = selection.getRangeAt(i).cloneContents?.();
    if (fragment) box.appendChild(fragment as never);
  }
  event.clipboardData?.setData('text/plain', selection.toString() + suffix);
  event.clipboardData?.setData(
    'text/html',
    `${box.innerHTML}<p>-----------------------------------------<br>内容来自 ${escapeHtml(href)}</p>`,
  );
  return 'appended';
}

type ClickEventLike = {
  target?: unknown;
  preventDefault: () => void;
  stopImmediatePropagation: () => void;
};

/**
 * Handles a click on the copy button of a read-only code block inside a
 * protected element (listen in the capture phase on window, before the
 * button's own handler). Disabled swallows the click; append copies the code
 * plus the page address through `copy`.
 */
export function handleCodeCopyClick(
  event: ClickEventLike,
  mode: CopyMode,
  href: string,
  copy: (text: string) => void,
): ClipboardResult {
  if (mode === 'none') return 'ignored';
  let target = event.target as ElementLike | null | undefined;
  if (target && target.nodeType === 3) target = target.parentElement;
  const button = target?.closest?.(CODE_BLOCK_COPY_BUTTON);
  if (!button || !button.closest?.(`[${COPY_PROTECTED_ATTR}]`)) {
    return 'ignored';
  }
  event.preventDefault();
  event.stopImmediatePropagation();
  const payload = copyPayload(
    button.closest?.('.codeblock-wrapper')?.querySelector?.('pre code')
      ?.textContent || '',
    mode,
    href,
  );
  if (payload === null) return 'blocked';
  copy(payload);
  return 'appended';
}
