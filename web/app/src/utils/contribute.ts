import type { NodeListItem } from '@/assets/type';
import type { NavItem } from '@/utils/tree';

/** 更新说明的最大长度，和后端 ContributeMaxReasonChars 一致 */
export const CONTRIBUTE_REASON_MAX = 500;

export interface ContributeFolder {
  id: string;
  /** 栏目 / 上级目录 / 目录；只有一个栏目时不带栏目名 */
  label: string;
}

/**
 * 新增文档可选的目录：访客目录里的文件夹。
 * 只用文档列表接口返回的内容，访客看不到的目录不会出现在这里；
 * 上级不在列表里的文件夹只显示能看到的那几级。
 */
export function contributeFolders(
  navList: NavItem[],
  navDataMap: Record<string, NodeListItem[]>,
): ContributeFolder[] {
  const navs = navList.length > 0 ? navList : [{ id: '', name: '' }];
  return navs.flatMap(nav => {
    const folders = new Map(
      (navDataMap[nav.id] ?? [])
        .filter(node => node.type === 1)
        .map(node => [node.id, node]),
    );
    return [...folders.values()]
      .map(folder => {
        const names: string[] = [];
        const seen = new Set<string>();
        let current: NodeListItem | undefined = folder;
        while (current && !seen.has(current.id)) {
          seen.add(current.id);
          names.unshift(current.name);
          current = folders.get(current.parent_id);
        }
        if (navs.length > 1) names.unshift(nav.name);
        return { id: folder.id, label: names.join(' / ') };
      })
      .sort((a, b) => a.label.localeCompare(b.label, 'zh'));
  });
}
