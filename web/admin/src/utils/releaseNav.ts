// Which of the unreleased navs (new, renamed or moved ones) a release takes
// along, and what the publish dialog sends (backend domain.CreateKBReleaseReq).
// Kept free of UI imports so it can be unit tested.
import type { GithubComChaitinPandaWikiApiNodeV1NodeListGroupNavResp as NavGroup } from '@/request/types';

export type UnreleasedNav = {
  id: string;
  name: string;
  /** not on the site at all; otherwise it is there with an earlier name or position */
  isNew: boolean;
  /** its unpublished documents and folders */
  nodeIds: string[];
};

export const unreleasedNavs = (groups: NavGroup[]): UnreleasedNav[] =>
  groups
    .filter(nav => nav.is_released === false && nav.nav_id)
    .map(nav => ({
      id: nav.nav_id!,
      name: nav.nav_name || '未分类',
      isNew: !nav.in_release,
      nodeIds: (nav.list || []).map(it => it.id!),
    }));

/** how many documents and folders of the nav are ticked */
const tickedIn = (nav: UnreleasedNav, selected: string[]) =>
  nav.nodeIds.filter(id => selected.includes(id)).length;

/**
 * Whether the nav is published, and why. All are ticked unless the user
 * unticked them; one with ticked documents always is (locked): they would
 * have no place on the site without it.
 */
export function navChoice(
  nav: UnreleasedNav,
  selected: string[],
  unticked: ReadonlySet<string>,
) {
  const count = tickedIn(nav, selected);
  const locked = count > 0;
  const ticked = locked || !unticked.has(nav.id);
  let hint = '';
  if (locked) {
    hint = `已勾选其中 ${count} 个文档/文件夹，必须一起发布；不想发布请先取消勾选它们`;
  } else if (!ticked) {
    hint = nav.isNew
      ? '不发布：前台不出现，仍为未发布'
      : '不发布：前台保持现在的名称和顺序';
  }
  return { ticked, locked, hint };
}

/**
 * nav_ids and node_ids of the request. Unpublished folders always go along
 * (folderIds), except those of a new nav that is not published.
 */
export function releaseSelection(
  navs: UnreleasedNav[],
  selected: string[],
  folderIds: string[],
  unticked: ReadonlySet<string>,
) {
  const isTicked = (nav: UnreleasedNav) =>
    navChoice(nav, selected, unticked).ticked;
  const left = new Set(
    navs.filter(nav => nav.isNew && !isTicked(nav)).flatMap(nav => nav.nodeIds),
  );
  return {
    nav_ids: navs.filter(isTicked).map(nav => nav.id),
    node_ids: Array.from(
      new Set([...selected, ...folderIds.filter(id => !left.has(id))]),
    ),
  };
}
