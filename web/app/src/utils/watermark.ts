/**
 * Page watermark rules (kept free of imports so tests can load the file on
 * its own).
 *
 * The setting comes from the web app settings: "hidden" and "visible" turn
 * the watermark on; a missing, empty or unknown value means no watermark.
 */

/** Opacity of the watermark text, or null when there is no watermark. */
export function watermarkOpacity(setting?: string | null): number | null {
  if (setting === 'visible') return 0.1;
  if (setting === 'hidden') return 0.01;
  return null;
}

/**
 * Lines drawn in each watermark tile: "<name> <time>" first, where the name
 * is the signed-in member's name or "访客" (no phone number or email), then
 * the admin's custom text, one line per line, blank lines dropped.
 */
export function watermarkLines(
  username: string | null | undefined,
  time: string,
  content?: string | null,
): string[] {
  const name = username?.trim() || '访客';
  const extra = (content || '')
    .split('\n')
    .map(line => line.trim())
    .filter(Boolean);
  return [`${name} ${time}`, ...extra];
}

/** Pages without a watermark: the login page (nobody is signed in yet). */
export function watermarkSkipped(pathname?: string | null): boolean {
  if (!pathname) return false;
  return /(^|\/)auth(\/|$)/.test(pathname);
}
