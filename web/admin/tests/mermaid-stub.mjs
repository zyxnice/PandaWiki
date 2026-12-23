// Stand-in for mermaid in tests/safe-rendering.test.mjs: records the
// configuration and returns a canned SVG.
const calls = [];
export const mermaidCalls = calls;
export default {
  initialize: config => calls.push(config),
  render: async () => ({ svg: globalThis.__mermaidSvg || '<svg></svg>' }),
};
