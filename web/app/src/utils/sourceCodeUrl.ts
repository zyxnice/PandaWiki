/**
 * Source code of this front end, linked in the footer (AGPL-3.0 section 13).
 * Deployments of a modified build set SOURCE_CODE_URL (read by the server at
 * runtime) to where that source is published.
 *
 * The admin console's system settings dialog links DEFAULT_SOURCE_CODE_URL
 * too (it is a static build and cannot read SOURCE_CODE_URL).
 */
export const DEFAULT_SOURCE_CODE_URL = 'https://github.com/zyxnice/PandaWiki';

let warned = false;

/**
 * The value goes into an href, so only an absolute http(s) URL is accepted.
 * Unset or blank gives the default; anything else (javascript:, data:,
 * relative or protocol-relative paths, text that is not a URL) also gives the
 * default, with one warning in the server log.
 */
export function resolveSourceCodeUrl(value?: string): string {
  const raw = value?.trim();
  if (!raw) return DEFAULT_SOURCE_CODE_URL;
  try {
    const url = new URL(raw);
    if (url.protocol === 'http:' || url.protocol === 'https:') return url.href;
  } catch {
    // not an absolute URL
  }
  if (!warned) {
    warned = true;
    console.warn(
      `SOURCE_CODE_URL is not an absolute http(s) URL, using ${DEFAULT_SOURCE_CODE_URL}`,
    );
  }
  return DEFAULT_SOURCE_CODE_URL;
}
