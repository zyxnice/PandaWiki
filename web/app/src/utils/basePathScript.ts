/**
 * Inline script that hands the knowledge base's base path to the browser
 * (`window._BASE_PATH_`). The path comes from the configured base URL, so it
 * is written as a JSON string literal with `<` escaped: quotes cannot end the
 * string and `</script>` cannot end the script.
 */
export const basePathScript = (basePath: string) =>
  `window._BASE_PATH_ = ${JSON.stringify(basePath).replace(/</g, '\\u003c')};`;
