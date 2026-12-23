import { Box } from '@mui/material';
import { ActiveTab } from '.';

/** How the figures of the page are counted. */
const StatNote = ({ tab }: { tab: ActiveTab }) => (
  <Box sx={{ mt: 2, fontSize: 12, lineHeight: '20px', color: 'text.tertiary' }}>
    {tab === 1 ? (
      <>
        统计口径：按一次次的访问记录统计最近 24
        个整点小时和当前这个小时。访问用户数按浏览器会话去重，来源 IP 数按 IP
        去重。原始访问记录只保留约 24 小时。数字约每分钟更新一次。
      </>
    ) : (
      <>
        统计口径：原始访问记录只保留约 24
        小时，更早的数据来自每小时一次的汇总（保留 90
        天），这里是两部分相加。访问用户数和来源 IP
        数在每个小时内去重，同一个人在不同小时来访会重复计算，所以会高于实际人数。来源域名和客户端每小时只记录前
        10
        名，数量少的可能没有计入。没有汇总数据的日期不计入合计，见按天趋势。数字约每
        5 分钟更新一次。
      </>
    )}
  </Box>
);

export default StatNote;
