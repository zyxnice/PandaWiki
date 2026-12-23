import { navChoice, UnreleasedNav } from '@/utils/releaseNav';
import { Box, Checkbox, Stack } from '@mui/material';

interface UnreleasedNavsProps {
  navs: UnreleasedNav[];
  /** ids of the ticked documents and folders */
  selected: string[];
  /** ids of the navs the user unticked */
  unticked: ReadonlySet<string>;
  onChange: (unticked: Set<string>) => void;
}

/** 发布窗口里的未发布目录：默认全部发布，可以逐个取消 */
const UnreleasedNavs = ({
  navs,
  selected,
  unticked,
  onChange,
}: UnreleasedNavsProps) => {
  const choices = navs.map(nav => ({
    nav,
    ...navChoice(nav, selected, unticked),
  }));

  const toggle = (id: string) => {
    const next = new Set(unticked);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    onChange(next);
  };

  return (
    <Stack sx={{ mt: 1 }}>
      <Box sx={{ fontSize: 14, mb: 0.5 }}>
        未发布目录
        <Box
          component='span'
          sx={{ color: 'text.tertiary', fontSize: 12, pl: 1 }}
        >
          共 {navs.length} 个，已选中 {choices.filter(it => it.ticked).length}{' '}
          个
        </Box>
      </Box>
      <Stack sx={{ maxHeight: 160, overflowY: 'auto' }}>
        {choices.map(({ nav, ticked, locked, hint }) => (
          <Stack
            key={nav.id}
            direction='row'
            component='label'
            alignItems='center'
            gap={1}
            sx={{
              flexShrink: 0,
              fontSize: 14,
              py: 0.25,
              cursor: locked ? 'default' : 'pointer',
            }}
          >
            <Checkbox
              size='small'
              sx={{ p: 0.5 }}
              checked={ticked}
              disabled={locked}
              onChange={() => toggle(nav.id)}
            />
            <Box sx={{ wordBreak: 'break-all' }}>{nav.name}</Box>
            {hint && (
              <Box sx={{ color: 'text.tertiary', fontSize: 12, flexShrink: 1 }}>
                {hint}
              </Box>
            )}
          </Stack>
        ))}
      </Stack>
    </Stack>
  );
};

export default UnreleasedNavs;
