import { memberTimeText, type SyncedMember } from '@/utils/authGroupSync';
import { Box } from '@mui/material';

/** name and account of a member of the knowledge base */
export const MemberName = ({
  name,
  member,
}: {
  name?: string;
  member: SyncedMember;
}) => (
  <Box component='span' sx={{ wordBreak: 'break-word' }}>
    {name}
    {member.account && member.account !== name && (
      <Box component='span' sx={{ color: 'text.tertiary', ml: 1 }}>
        {member.account}
      </Box>
    )}
  </Box>
);

/** when a member joined and signed in last, and whether WeCom has them */
export const MemberTime = ({ member }: { member: SyncedMember }) => (
  <Box sx={{ color: 'text.secondary' }}>
    {memberTimeText(member)}
    {member.out_of_sync && (
      <Box component='span' sx={{ color: 'warning.main', ml: 1 }}>
        不在企业微信部门中
      </Box>
    )}
  </Box>
);
