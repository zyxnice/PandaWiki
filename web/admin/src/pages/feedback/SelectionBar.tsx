import { Button, Stack } from '@mui/material';
import { ReactNode } from 'react';

/** Height the bar takes from the table below it (px). */
export const SELECTION_BAR_HEIGHT = 44;

/** What to do with the selected rows; nothing while none is selected. */
const SelectionBar = ({
  count,
  onClear,
  children,
}: {
  count: number;
  onClear: () => void;
  children: ReactNode;
}) => {
  if (count === 0) return null;
  return (
    <Stack
      direction='row'
      alignItems='center'
      gap={1}
      sx={{ height: SELECTION_BAR_HEIGHT, px: 3, fontSize: 14 }}
    >
      已选 {count} 条{children}
      <Button size='small' onClick={onClear}>
        取消选择
      </Button>
    </Stack>
  );
};

export default SelectionBar;
