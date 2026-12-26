'use client';
import Logo from '@/assets/images/logo.png';
import noDocImage from '@/assets/images/no-doc.png';
import { useBasePath } from '@/hooks';
import { useStore } from '@/provider';
import { postShareV1ChatSearch } from '@/request/ShareChatSearch';
import { DomainNodeContentChunkSSE } from '@/request/types';
import { getCaptchaToken } from '@/utils/captcha';
import { getImagePath } from '@/utils/getImagePath';
import { groupSearchResults } from '@/utils/searchResults';
import {
  alpha,
  Box,
  Button,
  CircularProgress,
  IconButton,
  InputAdornment,
  Skeleton,
  Stack,
  styled,
  TextField,
  Typography,
} from '@mui/material';
import {
  IconFasong,
  IconJinsousuo,
  IconMianbaoxie,
  IconWenjian,
} from '@panda-wiki/icons';
import Image from 'next/image';
import React, { useState } from 'react';

const StyledSearchResultItem = styled(Stack)(({ theme }) => ({
  position: 'relative',
  '&::before': {
    content: '""',
    position: 'absolute',
    top: 0,
    left: 0,
    width: '100%',
    borderBottom: '1px dashed',
    borderColor: alpha(theme.palette.text.primary, 0.1),
  },
  '&::after': {
    content: '""',
    position: 'absolute',
    bottom: 0,
    left: 0,
    width: '100%',
    borderBottom: '1px dashed',
    borderColor: alpha(theme.palette.text.primary, 0.1),
  },
  padding: theme.spacing(2),
  borderRadius: '8px',
  cursor: 'pointer',
  transition: 'all 0.2s ease-in-out',
  '&:hover': {
    backgroundColor: alpha(theme.palette.text.primary, 0.02),
    '.hover-primary': {
      color: 'primary.main',
    },
  },
}));

const SearchDocSkeleton = () => {
  return (
    <StyledSearchResultItem>
      <Stack gap={1}>
        <Skeleton variant='rounded' height={16} width={200} />
        <Skeleton variant='rounded' height={22} width={400} />
        <Skeleton variant='rounded' height={16} width={500} />
      </Stack>
    </StyledSearchResultItem>
  );
};
interface SearchDocContentProps {
  inputRef: React.RefObject<HTMLInputElement | null>;
  placeholder: string;
}

const SearchDocContent: React.FC<SearchDocContentProps> = ({
  inputRef,
  placeholder,
}) => {
  const { kbDetail } = useStore();
  const basePath = useBasePath();
  // 模糊搜索相关状态
  const [fuzzySuggestions, setFuzzySuggestions] = useState<string[]>([]);
  const [showFuzzySuggestions, setShowFuzzySuggestions] = useState(false);
  const [input, setInput] = useState('');
  const [hasSearch, setHasSearch] = useState(false);
  // 上一次搜索没有成功：不能说成没有结果
  const [searchFailed, setSearchFailed] = useState(false);
  // 上一次搜的词，失败后“重试”再搜它
  const [searchedText, setSearchedText] = useState('');
  // 搜索结果相关状态
  const [searchResults, setSearchResults] = useState<
    DomainNodeContentChunkSSE[]
  >([]);
  const [isSearching, setIsSearching] = useState(false);

  // 处理输入变化，显示模糊搜索建议
  const handleInputChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const value = e.target.value;
    setInput(value);

    // if (value.trim().length > 0) {
    //   // 改进的模糊搜索逻辑
    //   const filtered = mockFuzzySuggestions
    //     .filter(suggestion => {
    //       const lowerSuggestion = suggestion.toLowerCase();
    //       const lowerValue = value.toLowerCase();
    //       // 支持前缀匹配和包含匹配
    //       return (
    //         lowerSuggestion.startsWith(lowerValue) ||
    //         lowerSuggestion.includes(lowerValue)
    //       );
    //     })
    //     .slice(0, 5); // 限制显示数量

    //   setFuzzySuggestions(filtered);
    //   setShowFuzzySuggestions(true);
    // } else {
    //   setShowFuzzySuggestions(false);
    //   setFuzzySuggestions([]);
    // }
  };

  // 选择模糊搜索建议
  const handleFuzzySuggestionClick = (suggestion: string) => {
    setInput(suggestion);
    setShowFuzzySuggestions(false);
    setFuzzySuggestions([]);
  };

  // 执行搜索；text 默认是输入框里的
  const handleSearch = async (text: string = input) => {
    if (isSearching) return;
    if (!text.trim()) return;

    setIsSearching(true);
    setSearchedText(text);
    setSearchResults([]);
    setShowFuzzySuggestions(false);
    setFuzzySuggestions([]);

    let token = '';
    try {
      token = await getCaptchaToken(basePath);
    } catch {
      // 页面上写明失败，可以重试
      setSearchFailed(true);
      setHasSearch(true);
      setIsSearching(false);
      return;
    }
    postShareV1ChatSearch({ message: text, captcha_token: token })
      .then(res => {
        setSearchResults(res.node_result || []);
        setSearchFailed(false);
        setHasSearch(true);
      })
      .catch(() => {
        // 错误原因已由请求层提示，几秒后消失；这里留一句在页面上
        setSearchFailed(true);
        setHasSearch(true);
      })
      .finally(() => {
        setIsSearching(false);
      });
  };

  // 处理搜索结果点击
  const handleSearchResultClick = (result: DomainNodeContentChunkSSE) => {
    window.open(`${basePath}/node/${result.node_id}`, '_blank');
  };

  // 处理键盘事件
  const handleKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      handleSearch();
    }
  };

  // 高亮显示匹配的文本
  const highlightMatch = (text: string, query: string) => {
    if (!query.trim()) return text;

    // 转义特殊字符，避免正则表达式错误
    const escapedQuery = query.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    const regex = new RegExp(`(${escapedQuery})`, 'gi');
    const parts = text.split(regex);

    return parts.map((part, index) => {
      // 检查是否匹配（不区分大小写）
      if (part.toLowerCase() === query.toLowerCase()) {
        return (
          <Box
            component='span'
            key={index}
            sx={{
              color: 'primary.main',
            }}
          >
            {part}
          </Box>
        );
      }
      return part;
    });
  };

  // 直接匹配在前，其余归到“可能相关”
  const { hint, main, more } = groupSearchResults(searchResults);
  const renderResult = (result: DomainNodeContentChunkSSE) => (
    <StyledSearchResultItem
      direction='row'
      justifyContent='space-between'
      alignItems='center'
      key={result.node_id}
      gap={2}
      onClick={() => handleSearchResultClick(result)}
    >
      <Stack sx={{ flex: 1, width: 0 }} gap={0.5}>
        {/* 路径 */}
        <Typography
          variant='caption'
          sx={{
            color: 'text.tertiary',
            fontSize: 12,
            display: 'block',
          }}
        >
          {(result.node_path_names || []).length > 0
            ? result.node_path_names?.join(' > ')
            : result.name}
        </Typography>

        {/* 标题和图标 */}

        <Typography
          variant='h6'
          className='hover-primary'
          sx={{
            gap: 0.5,
            display: 'flex',
            alignItems: 'center',
            fontSize: 14,
            fontWeight: 600,
            color: 'text.primary',
            flex: 1,
            textOverflow: 'ellipsis',
            overflow: 'hidden',
            whiteSpace: 'nowrap',
          }}
        >
          {result.emoji || <IconWenjian />} {result.name}
        </Typography>

        {/* 描述 */}
        <Typography
          variant='body2'
          sx={{
            color: 'text.tertiary',
            fontSize: 12,
            lineHeight: 1.5,
            textOverflow: 'ellipsis',
            overflow: 'hidden',
            whiteSpace: 'nowrap',
          }}
        >
          {result.summary || '暂无摘要'}
        </Typography>
      </Stack>
      <IconMianbaoxie sx={{ fontSize: 12 }} />
    </StyledSearchResultItem>
  );

  return (
    <Box>
      <Stack
        direction='row'
        alignItems='center'
        justifyContent='center'
        gap={2}
        sx={{ mb: 3, mt: 1 }}
      >
        <Image
          src={getImagePath(kbDetail?.settings?.icon || Logo.src, basePath)}
          alt='logo'
          width={46}
          height={46}
          unoptimized
          style={{
            objectFit: 'contain',
          }}
        />
        <Typography
          variant='h6'
          sx={{ fontSize: 32, color: 'text.primary', fontWeight: 700 }}
        >
          {kbDetail?.settings?.title}
        </Typography>
      </Stack>
      {/* 搜索输入框 */}
      <TextField
        ref={inputRef}
        value={input}
        placeholder={placeholder}
        onChange={handleInputChange}
        onKeyDown={handleKeyDown}
        fullWidth
        autoFocus
        sx={theme => ({
          boxShadow: `0px 20px 40px 0px ${alpha(theme.palette.text.primary, 0.06)}`,
          borderRadius: 2,
          '& .MuiInputBase-root': {
            fontSize: 16,
            backgroundColor: theme.palette.background.default,
            '& fieldset': {
              borderColor: alpha(theme.palette.text.primary, 0.1),
            },
            '&:hover fieldset': {
              borderColor: 'primary.main',
            },
            '&.Mui-focused fieldset': {
              borderColor: `${theme.palette.primary.main} !important`,
              borderWidth: 1,
            },
          },
          '& .MuiInputBase-input': {
            py: 1.5,
          },
        })}
        slotProps={{
          input: {
            startAdornment: (
              <InputAdornment position='start'>
                <IconJinsousuo sx={{ fontSize: 20, color: 'text.secondary' }} />
              </InputAdornment>
            ),
            endAdornment: (
              <InputAdornment position='end'>
                <IconButton
                  size='small'
                  onClick={() => handleSearch()}
                  disabled={!input.trim() || isSearching}
                  sx={{
                    color: 'primary.main',
                    '&:hover': { bgcolor: 'primary.lighter' },
                    '&.Mui-disabled': { color: 'action.disabled' },
                  }}
                >
                  {isSearching ? (
                    <CircularProgress size={20} />
                  ) : (
                    <IconFasong
                      sx={{
                        fontSize: 22,
                      }}
                    />
                  )}
                </IconButton>
              </InputAdornment>
            ),
          },
        }}
      />
      {/* 模糊搜索建议列表 */}
      {showFuzzySuggestions && fuzzySuggestions.length > 0 && (
        <Stack
          sx={{
            mt: 1,
            position: 'relative',
            zIndex: 1000,
          }}
          gap={0.5}
        >
          {fuzzySuggestions.map((suggestion, index) => (
            <Box
              key={index}
              onClick={() => handleFuzzySuggestionClick(suggestion)}
              sx={{
                py: 1,
                px: 2,
                borderRadius: '6px',
                cursor: 'pointer',
                transition: 'all 0.2s',
                bgcolor: 'transparent',
                color: 'text.primary',
                '&:hover': {
                  bgcolor: 'action.hover',
                },
                display: 'flex',
                alignItems: 'center',
                width: 'auto',
                fontSize: 14,
                fontWeight: 400,
              }}
            >
              {highlightMatch(suggestion, input)}
            </Box>
          ))}
        </Stack>
      )}
      {/* 搜索结果列表 */}
      {searchResults.length > 0 && (
        <Box sx={{ mt: 2 }}>
          {/* 搜索结果统计 */}
          <Typography
            variant='body2'
            sx={{
              color: 'text.tertiary',
              mb: 2,
              fontSize: 14,
              // 最窄的手机上也只占一行，下面列表的高度按一行算
              '@media (max-width: 345px)': { fontSize: 12 },
            }}
          >
            {hint}
          </Typography>

          {/* 搜索结果列表 */}
          <Stack sx={{ overflow: 'auto', maxHeight: 'calc(100vh - 334px)' }}>
            {main.map(renderResult)}
            {more.length > 0 && (
              <Typography
                variant='body2'
                sx={{
                  color: 'text.tertiary',
                  mt: 3,
                  mb: 2,
                  fontSize: 14,
                }}
              >
                可能相关
              </Typography>
            )}
            {more.map(renderResult)}
          </Stack>
        </Box>
      )}

      {searchResults.length === 0 && !isSearching && hasSearch && (
        <Box sx={{ my: 5, textAlign: 'center' }}>
          <Image src={noDocImage} alt='暂无结果' width={250} />
          {searchFailed ? (
            <Stack
              direction='row'
              alignItems='center'
              justifyContent='center'
              gap={1}
            >
              <Typography variant='body2' sx={{ color: 'text.tertiary' }}>
                搜索失败，请重试
              </Typography>
              <Button
                size='small'
                variant='outlined'
                onClick={() => handleSearch(searchedText)}
              >
                重试
              </Button>
            </Stack>
          ) : (
            <Typography variant='body2' sx={{ color: 'text.tertiary' }}>
              暂无相关结果
            </Typography>
          )}
        </Box>
      )}

      {/* 搜索中状态 */}
      {isSearching && (
        <Stack sx={{ mt: 2 }}>
          {[...Array(3)].map((_, index) => (
            <SearchDocSkeleton key={index} />
          ))}
        </Stack>
      )}
    </Box>
  );
};

export default SearchDocContent;
