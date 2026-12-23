/** The notice of the upstream project; it is always shown (see the README). */
export const UPSTREAM_NOTICE = '本网站由 PandaWiki 提供技术支持';

/**
 * The text under an answer opened from a WeCom message: the one of the bot,
 * or the one of the knowledge base while the bot has none (an empty text is
 * none: the setting is saved as '').
 */
export const answerDisclaimer = (
  bot: { disclaimer_content?: string } | null | undefined,
  site: { disclaimer_settings?: { content?: string } } | null | undefined,
): string =>
  bot?.disclaimer_content?.trim() ||
  site?.disclaimer_settings?.content?.trim() ||
  '';
