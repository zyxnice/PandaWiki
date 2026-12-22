'use client';
import { useStore } from '@/provider';
import { DEFAULT_SOURCE_CODE_URL } from '@/utils/sourceCodeUrl';
import { Link } from '@mui/material';

/**
 * Small "源代码" link (AGPL-3.0 section 13) for pages without the site
 * footer (widget, h5-chat). Inherits the surrounding text style.
 */
const SourceCodeLink = () => {
  const { sourceCodeUrl } = useStore();
  return (
    <Link
      href={sourceCodeUrl || DEFAULT_SOURCE_CODE_URL}
      target='_blank'
      rel='noopener noreferrer'
      color='inherit'
      underline='hover'
      sx={{ whiteSpace: 'nowrap' }}
    >
      源代码
    </Link>
  );
};

export default SourceCodeLink;
