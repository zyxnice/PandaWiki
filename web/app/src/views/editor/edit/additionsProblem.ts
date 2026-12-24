import type { UseTiptapReturn } from '@ctzhian/tiptap';
import {
  additionLabel,
  contributeAdditions,
} from '@panda-wiki/ui/contributeCheck';

const LISTED = 3;

/**
 * 提交前先查一遍后台采纳时要查的内容，让投稿人当场知道要改哪里。只是提示：真正
 * 拦住的是后台，所以查不了时照常提交。
 * @returns refused：要先改掉才能提交的内容；warning：可以提交，但很可能不能采纳
 */
export function additionsProblem(
  editor: NonNullable<UseTiptapReturn['editor']>,
  markdown: boolean,
  original: string,
  content: string,
): { refused?: string; warning?: string } {
  try {
    const { added } = contributeAdditions(
      editor,
      { content: original, markdown },
      { content, markdown },
      5000,
    );
    if (added.length === 0) return {};
    const flowcharts = added.filter(it => it.kind === '流程图');
    const list = flowcharts.length > 0 ? flowcharts : added;
    const where =
      list.slice(0, LISTED).map(additionLabel).join('；') +
      (list.length > LISTED ? `；等 ${list.length} 处` : '');
    if (flowcharts.length > 0)
      return {
        refused: `投稿暂不支持新增或修改流程图，请在正文里用文字说明。${where}`,
      };
    return {
      refused:
        `投稿只能保留原文里已有的图片、附件、音视频、内嵌页面和特殊样式，请删除：${where}` +
        (markdown ? '。如果是代码示例，请放进 ``` 代码块' : ''),
    };
  } catch (error) {
    console.error(error);
    return {
      warning:
        '正文太长，或者有编辑器显示不出来的写法，审核时可能无法采纳，建议先看一下预览',
    };
  }
}
