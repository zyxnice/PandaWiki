/** how long after a dialog closed Enter or Space is still taken as meant for it */
const LEFTOVER_MS = 800;

/**
 * MUI's Dialog, and a plain Modal used as one ("智能问答" of the front site).
 * Menus, selects and other popovers and drawers are Modals too, but pressing
 * the button once more is how they are opened again.
 */
const DIALOG = '.MuiModal-root:not(.MuiPopover-root):not(.MuiDrawer-root)';

/** the keys that click a button; a text gets them as what is typed */
const isClick = (e: KeyboardEvent) => e.key === 'Enter' || e.key === ' ';
const isText = (el: Element) =>
  el.matches?.('input, textarea, select') ||
  (el as HTMLElement).isContentEditable;

/**
 * A dialog that closes gives the focus back to the button that opened it, as
 * it should. An Enter or Space right after "添加" (pressed once more to be
 * sure, or still held down) then clicked that button: an empty dialog opened
 * again. Such a key is ignored; the focus stays where it is, and both keys
 * work as usual a moment later, or at once after Escape or Tab.
 *
 * For all dialogs of a site (the admin site and the front site), call it once.
 * @returns stops it again
 */
export const ignoreEnterAfterDialog = () => {
  // the dialog that has the focus, and the button that got it back from one
  let dialog: Element | null = null;
  let returned: { to: EventTarget | null; at: number } | null = null;
  // the last thing done was a click, Enter or Space, not moving about with the
  // keys
  let confirming = false;
  // an ignored Space is down
  let spaceDown = false;

  const onFocus = (e: FocusEvent) => {
    const to = e.target as Element;
    const from = dialog;
    dialog = to.closest?.(DIALOG) ?? null;
    if (!from || from === dialog) return;
    // a menu opened in a dialog comes after it in the page
    const closed =
      !from.isConnected ||
      !!(to.compareDocumentPosition(from) & Node.DOCUMENT_POSITION_FOLLOWING);
    returned =
      closed && confirming && !isText(to) ? { to, at: Date.now() } : null;
  };
  const onKeyDown = (e: KeyboardEvent) => {
    confirming = isClick(e);
    spaceDown = false;
    if (!returned) return;
    if (
      confirming &&
      returned.to === e.target &&
      (e.repeat || Date.now() - returned.at < LEFTOVER_MS)
    ) {
      e.preventDefault();
      e.stopPropagation();
      spaceDown = e.key === ' ';
    } else {
      returned = null;
    }
  };
  // Space clicks when it is released: Firefox and MUI's elements that are no
  // <button> do so even if the keydown was ignored
  const onKeyUp = (e: KeyboardEvent) => {
    if (e.key !== ' ' || !spaceDown) return;
    spaceDown = false;
    e.preventDefault();
    e.stopPropagation();
  };
  const onPointerDown = (e: PointerEvent) => {
    confirming = true;
    returned = null;
    // a click on the page moves the focus there by itself
    dialog = (e.target as Element).closest?.(DIALOG) ?? null;
  };

  // before the page itself sees them
  document.addEventListener('focusin', onFocus, true);
  document.addEventListener('keydown', onKeyDown, true);
  document.addEventListener('keyup', onKeyUp, true);
  document.addEventListener('pointerdown', onPointerDown, true);
  return () => {
    document.removeEventListener('focusin', onFocus, true);
    document.removeEventListener('keydown', onKeyDown, true);
    document.removeEventListener('keyup', onKeyUp, true);
    document.removeEventListener('pointerdown', onPointerDown, true);
  };
};
