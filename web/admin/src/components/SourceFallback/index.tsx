// Shows the stored text of a document or version when it cannot be displayed
// (an error while rendering its children), instead of emptying the page.
// Used by components/VersionDiff and the document editor.
import { Box, type SxProps, type Theme } from '@mui/material';
import { Component, useEffect, type ErrorInfo, type ReactNode } from 'react';

const noticeSx = {
  mb: 2,
  px: 1.5,
  py: 1,
  borderRadius: 1,
  fontSize: 12,
  color: 'warning.main',
  bgcolor: 'action.hover',
};

interface SourceFallbackProps {
  /** the stored text, shown as text */
  source: string;
  /** one plain sentence for the user; the error itself goes to the console */
  notice: ReactNode;
  /**
   * shown instead of notice when the children had been shown and failed
   * later (their effects ran: an editor may have saved on the way out)
   */
  laterNotice?: ReactNode;
  /**
   * how long (ms) the children must stay on the page to count as shown; 0
   * when they save on the way out even if nobody edited (a restored backup)
   */
  shownAfter?: number;
  /** the children failed, the text is shown instead */
  onFailed?: () => void;
  /** around the notice and the text */
  sx?: SxProps<Theme>;
  children: ReactNode;
}

// The first display takes several rounds (links, code blocks and so on render
// on their own): failing within it is failing to open, nobody edited yet
const SHOWN_AFTER = 500;

// rendered next to the children: reports once they stayed on the page
const Shown = ({ after, onShown }: { after: number; onShown: () => void }) => {
  useEffect(() => {
    // 0: at once, in the same round as the effects of the children
    if (after === 0) return onShown();
    const timer = setTimeout(onShown, after);
    return () => clearTimeout(timer);
  }, [after, onShown]);
  return null;
};

/**
 * Key it by what it shows: new content starts without the error. Children
 * that failed while being created never mounted, so their effects (saving,
 * leave checks) never ran; children that failed later did (laterNotice).
 */
class SourceFallback extends Component<
  SourceFallbackProps,
  { failed: boolean }
> {
  state = { failed: false };
  private shown = false;
  private markShown = () => {
    this.shown = true;
  };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    console.error('content could not be displayed', error, info.componentStack);
    this.props.onFailed?.();
  }

  render() {
    if (!this.state.failed)
      return (
        <>
          {this.props.children}
          <Shown
            after={this.props.shownAfter ?? SHOWN_AFTER}
            onShown={this.markShown}
          />
        </>
      );
    const { notice, laterNotice } = this.props;
    return (
      <Box sx={this.props.sx}>
        <Box sx={noticeSx}>
          {this.shown && laterNotice !== undefined ? laterNotice : notice}
        </Box>
        <Box
          component='pre'
          sx={{
            m: 0,
            fontSize: 13,
            whiteSpace: 'pre-wrap',
            wordBreak: 'break-word',
          }}
        >
          {this.props.source}
        </Box>
      </Box>
    );
  }
}

export default SourceFallback;
