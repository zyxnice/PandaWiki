'use client';

// 文档无法按格式显示时（渲染子组件出错），按纯文本显示原文，而不是整页出错。
// 原文只作为文本放进 <pre>，其中的任何内容都不会执行。
import { Box, type SxProps, type Theme } from '@mui/material';
import { Component, type ErrorInfo, type ReactNode } from 'react';
import { COPY_PROTECTED_ATTR } from '@/utils/copyProtection';

interface SourceFallbackProps {
  /** 原文，按纯文本显示 */
  source: string;
  /** 给读者看的一句话；技术细节只输出到控制台 */
  notice: ReactNode;
  /** 包住提示和原文的样式 */
  sx?: SxProps<Theme>;
  /** 原文按正文处理，受知识库的复制设置约束（data-copy-protected，见 components/copyProtection） */
  copyProtected?: boolean;
  children: ReactNode;
}

/** 用显示的内容做 key：换了内容就重新尝试按格式显示。 */
class SourceFallback extends Component<
  SourceFallbackProps,
  { failed: boolean }
> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    console.error('content could not be displayed', error, info.componentStack);
  }

  render() {
    if (!this.state.failed) return this.props.children;
    return (
      <Box sx={this.props.sx}>
        <Box
          sx={{
            mt: 3,
            mb: 2,
            px: 1.5,
            py: 1,
            borderRadius: 1,
            fontSize: 12,
            color: 'warning.main',
            bgcolor: 'action.hover',
          }}
        >
          {this.props.notice}
        </Box>
        <Box
          component='pre'
          {...(this.props.copyProtected
            ? { [COPY_PROTECTED_ATTR]: '' }
            : undefined)}
          sx={{
            m: 0,
            fontSize: 14,
            lineHeight: 1.75,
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
