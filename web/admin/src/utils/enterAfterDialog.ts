/** how long after a dialog closed Enter is still taken as meant for it */
const LEFTOVER_MS = 800;

/**
 * A dialog that closes gives the focus back to the button that opened it, as
 * it should. An Enter right after "添加" (pressed once more to be sure, or
 * still held down) then clicked that button: an empty dialog opened again.
 * Such an Enter is ignored; the focus stays where it is, and Enter works as
 * usual a moment later, or at once after Escape or Tab.
 *
 * For all dialogs of the site, call it once.
 * @returns stops it again
 */
export const ignoreEnterAfterDialog = () => {
  // the dialog that has the focus, and the button that got it back from one
  let dialog: Element | null = null;
  let returned: { to: EventTarget | null; at: number } | null = null;
  // the last thing done was a click or Enter, not moving about with the keys
  let confirming = false;

  const onFocus = (e: FocusEvent) => {
    const to = e.target as Element;
    const from = dialog;
    dialog = to.closest?.('.MuiDialog-root') ?? null;
    if (!from || from === dialog) return;
    // a menu opened in a dialog comes after it in the page
    const closed =
      !from.isConnected ||
      !!(to.compareDocumentPosition(from) & Node.DOCUMENT_POSITION_FOLLOWING);
    returned = closed && confirming ? { to, at: Date.now() } : null;
  };
  const onKeyDown = (e: KeyboardEvent) => {
    confirming = e.key === 'Enter' || e.key === ' ';
    if (!returned) return;
    if (
      e.key === 'Enter' &&
      returned.to === e.target &&
      (e.repeat || Date.now() - returned.at < LEFTOVER_MS)
    ) {
      e.preventDefault();
      e.stopPropagation();
    } else {
      returned = null;
    }
  };
  const onPointerDown = (e: PointerEvent) => {
    confirming = true;
    returned = null;
    // a click on the page moves the focus there by itself
    dialog = (e.target as Element).closest?.('.MuiDialog-root') ?? null;
  };

  // before the page itself sees them
  document.addEventListener('focusin', onFocus, true);
  document.addEventListener('keydown', onKeyDown, true);
  document.addEventListener('pointerdown', onPointerDown, true);
  return () => {
    document.removeEventListener('focusin', onFocus, true);
    document.removeEventListener('keydown', onKeyDown, true);
    document.removeEventListener('pointerdown', onPointerDown, true);
  };
};
