// Samples of tests/pages/markdown-compat.tsx that differ from origin/main on
// purpose, with the reason. Every other sample must give exactly what
// main.json records.
const NO_THROW =
  'main 解析时抛错（列表项里两段相邻文字合并），整篇打不开；现在能打开，公式以外的块在有序列表项开头时和 main 处理同类写法一样按文字显示';
const MISMATCHED =
  'main 的目录插件在创建时生成事务、下一帧才提交，内容已变时抛出未捕获的 “mismatched transaction”；现在下一帧按当前内容生成，不再抛错，显示和导出不变';
const IMAGE_ADDRESS =
  'main 导出图片时地址里的空格、括号和标题里的引号原样写出，再读回时整张图片变成一段文字；现在地址用 <> 包住并转义括号，标题里的引号转义，读回仍是同一张图片（地址、说明、标题都不变）';
const LINK_AMP =
  '导出时链接地址里的 & 写成 \\&（避免地址里的实体在读回时被还原成别的字符），读回的地址和 main 相同';
const HEADING_ID =
  'main 给不合结构的块里的标题加 id 时抛出未捕获的错误；现在跳过这个标题，不再抛错';

export const CHANGED = {
  'md/image': MISMATCHED,
  'md/ordered-image-only': MISMATCHED,
  'md/ordered-image-caption': MISMATCHED,
  'html/image': MISMATCHED,
  'html/image-width': MISMATCHED,
  'md/image-title': `${IMAGE_ADDRESS}；main 还抛出未捕获的 “contentMatchAt” 错误，现在不再抛错`,
  'html/image-paren': IMAGE_ADDRESS,
  'html/image-title': `${IMAGE_ADDRESS}；main 还抛出未捕获的 “mismatched transaction”，现在不再抛错`,
  'md/link-query': LINK_AMP,
  'html/link-query': LINK_AMP,
  'html/list-image': MISMATCHED,
  'setContent/paragraphs': MISMATCHED,
  'md/text-then-h3': HEADING_ID,
  'setContent/text-then-h3': HEADING_ID,
  'md/bullet-heading':
    HEADING_ID +
    '；main 抛错时没有执行到末尾补空段落那一步，现在和其他文档一样末尾有一个空段落',
  'setContent/bullet-heading': HEADING_ID,
  'md/ordered-math':
    'main 抛错整篇打不开；现在 “1. $$” 开头的列表项按公式显示，导出 “1. ” 下一行接公式，读回相同',
  'setContent/ordered-math': 'main 抛错；现在按公式显示',
  'html/list-math':
    'main 导出的 “1. $$” 再读回时抛错；现在读回仍是列表项里的公式',
  'md/ordered-lone-dollars': NO_THROW,
  'setContent/ordered-lone-dollars': NO_THROW,
  'md/ordered-details-3': NO_THROW,
  'setContent/ordered-details-3': NO_THROW,
  'md/ordered-start-5':
    'main 导出时编号一律从 1 开始，读回后起始编号丢失；现在从原来的编号导出',
  'html/ordered-start-5':
    'main 导出时编号一律从 1 开始；现在从原来的编号（5）导出，读回仍从 5 开始',
  'md/ordered-fence-10-4':
    '起始编号 10 导出为 “10.”（main 为 “1.”），读回内容相同',
  'md/ordered-alert-10-4':
    '起始编号 10 导出为 “10.”（main 为 “1.”），读回内容相同',
  'md/link-ftp':
    '不允许的地址（ftp）不导出成链接（main 导出成可点击的链接）；地址以文字保留在后面的括号里，读回是普通文字',
  'html/link-ftp':
    '不允许的地址（ftp）不导出成链接；地址以文字保留在后面的括号里，读回是普通文字',
  'html/link-ftp-hash':
    '不允许的地址不导出成链接；文字开头的 # 转义，读回不会变成标题，地址以文字保留',
  'html/block-link':
    'main 导出 Markdown 时块链接整块丢失；现在导出成普通链接，读回是行内链接',
  'md/escaped-text':
    'main 把反斜杠转义的字符（\\*、\\#、\\[ 等）整个丢掉；现在和上游 3.35 一样显示这个字符。导出时正文文字本来就不转义（main 原有），所以 \\<e\\> 导出后读回成 HTML，这一点没有改',
  'setContent/escaped-text': '同 md/escaped-text：转义的字符不再丢失',
  'md/line-start-escape':
    '同 md/escaped-text：\\# 和 1\\. 显示为 # 和 1.；导出时正文不转义（main 原有），读回成标题和列表',
  'setContent/line-start-escape': '同 md/escaped-text：转义的字符不再丢失',
};
