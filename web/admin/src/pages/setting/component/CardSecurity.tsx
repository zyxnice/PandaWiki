import { putApiV1App } from '@/request/App';
import { getApiProV1Block, postApiProV1Block } from '@/request/pro/Block';
import {
  ConstsCopySetting,
  ConstsWatermarkSetting,
  DomainAppDetailResp,
  DomainKnowledgeBaseDetail,
} from '@/request/types';
import { useAppSelector } from '@/store';
import {
  addBlockWords,
  blockWordsProblem,
  MAX_BLOCK_WORDS,
  MAX_BLOCK_WORD_LENGTH,
} from '@/utils/blockWords';
import { message } from '@ctzhian/ui';
import {
  BUSINESS_VERSION_PERMISSION,
  isFeatureImplemented,
} from '@/constant/version';
import { useFeatureValueSupported } from '@/hooks';
import {
  Autocomplete,
  Box,
  FormControlLabel,
  Radio,
  RadioGroup,
  TextField,
  styled,
} from '@mui/material';
import { useEffect, useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { FormItem, SettingCardItem } from './Common';
import FileAccessForm from './FileAccessForm';

const StyledRadioLabel = styled('div')(({ theme }) => ({
  width: 100,
}));

const StyledNote = styled('div')(({ theme }) => ({
  fontSize: 12,
  lineHeight: '20px',
  color: theme.palette.text.tertiary,
}));

/** The three watermark values; a missing or unknown one is no watermark (as in the app). */
const watermarkValue = (value?: string): ConstsWatermarkSetting =>
  value === ConstsWatermarkSetting.WatermarkHidden ||
  value === ConstsWatermarkSetting.WatermarkVisible
    ? value
    : ConstsWatermarkSetting.WatermarkDisabled;

/** The three copy values; a missing or unknown one is no restriction (as in the app). */
const copyValue = (value?: string): ConstsCopySetting =>
  value === ConstsCopySetting.CopySettingAppend ||
  value === ConstsCopySetting.CopySettingDisabled
    ? value
    : ConstsCopySetting.CopySettingNone;

/** What watermark and copy protection cannot do (shown under both settings). */
const PROTECTION_LIMITS =
  '水印和限制复制只能增加复制、外传的难度，挡不住截图、拍照、浏览器开发者工具、关闭脚本或打印；敏感内容请用访问权限控制谁能看到。';

const WatermarkForm = ({
  data,
  refresh,
}: {
  data?: DomainAppDetailResp;
  refresh: () => void;
}) => {
  const { kb_id } = useAppSelector(state => state.config);
  // implemented by this repository (IMPLEMENTED_FEATURES), not tied to the
  // license edition
  const enabled = useFeatureValueSupported('pageWatermark');
  const [watermarkIsEdit, setWatermarkIsEdit] = useState(false);
  const { control, handleSubmit, setValue, watch } = useForm({
    defaultValues: {
      watermark_setting: data
        ? watermarkValue(data.settings?.watermark_setting)
        : null,
      watermark_content: data?.settings?.watermark_content ?? '',
    },
  });

  const watermarkSetting = watch('watermark_setting');

  const handleSaveWatermark = handleSubmit(values => {
    if (!data?.id || values.watermark_setting === null) return;
    putApiV1App(
      { id: data.id },
      {
        kb_id,
        settings: {
          ...data?.settings,
          watermark_setting: values.watermark_setting,
          watermark_content: values.watermark_content,
        },
      },
    ).then(() => {
      message.success('保存成功');
      setWatermarkIsEdit(false);
      refresh();
    });
  });

  useEffect(() => {
    if (!data) return;
    setValue(
      'watermark_setting',
      watermarkValue(data.settings?.watermark_setting),
    );
    setValue('watermark_content', data.settings?.watermark_content ?? '');
  }, [data]);

  return (
    <SettingCardItem
      title='水印'
      isEdit={watermarkIsEdit}
      onSubmit={handleSaveWatermark}
      permission={enabled ? undefined : BUSINESS_VERSION_PERMISSION}
    >
      <FormItem label='水印开关'>
        <Controller
          control={control}
          name='watermark_setting'
          render={({ field }) => (
            <RadioGroup
              row
              {...field}
              onChange={e => {
                setWatermarkIsEdit(true);
                field.onChange(e.target.value);
              }}
            >
              <FormControlLabel
                value={ConstsWatermarkSetting.WatermarkVisible}
                control={<Radio size='small' />}
                label={<StyledRadioLabel>显性水印</StyledRadioLabel>}
              />
              <FormControlLabel
                value={ConstsWatermarkSetting.WatermarkHidden}
                control={<Radio size='small' />}
                label={<StyledRadioLabel>隐形水印</StyledRadioLabel>}
              />

              <FormControlLabel
                value={ConstsWatermarkSetting.WatermarkDisabled}
                control={<Radio size='small' />}
                label={<StyledRadioLabel>禁用</StyledRadioLabel>}
              />
            </RadioGroup>
          )}
        />
      </FormItem>
      {watermarkSetting !== ConstsWatermarkSetting.WatermarkDisabled && (
        <FormItem label='水印内容' sx={{ alignItems: 'flex-start' }}>
          <Controller
            control={control}
            name='watermark_content'
            render={({ field }) => (
              <TextField
                fullWidth
                {...field}
                placeholder='可选，显示在“姓名 + 时间”下方，支持多行'
                multiline
                minRows={2}
                onChange={e => {
                  setWatermarkIsEdit(true);
                  field.onChange(e.target.value);
                }}
              />
            )}
          />
        </FormItem>
      )}
      <StyledNote>
        前台的页面和问答窗口都会铺满水印，公开知识库里未登录的访客也会看到；嵌入在别的网站里的挂件同样显示（只盖住挂件窗口，不影响那个网站自己的页面，挂件没有单独的开关）。内容为“姓名
        +
        时间”：企业微信登录的访客显示姓名，其他情况显示“访客”，不显示手机号和邮箱；时间取自访客的电脑，可能不准。水印不影响点击和滚动。
        隐形水印肉眼几乎看不出，图片经过压缩、缩放或拍照后很可能无法辨认。
      </StyledNote>
      <StyledNote>{PROTECTION_LIMITS}</StyledNote>
    </SettingCardItem>
  );
};

const KeywordsForm = ({ kb }: { kb: DomainKnowledgeBaseDetail }) => {
  // implemented by this repository (IMPLEMENTED_FEATURES), not tied to the
  // license edition
  const enabled = useFeatureValueSupported('sensitiveContentFilter');
  const [questionInputValue, setQuestionInputValue] = useState('');
  const [isEdit, setIsEdit] = useState(false);
  // the stored list was read: saving replaces it, so it is not editable
  // before that
  const [loaded, setLoaded] = useState(false);

  const { control, handleSubmit, setValue, watch } = useForm({
    defaultValues: {
      interval: 0,
      content: '',
      block_words: [] as string[],
    },
  });

  const words = watch('block_words');

  const onSubmit = handleSubmit(async data => {
    if (!loaded) return;
    const problem = blockWordsProblem(data.block_words);
    if (problem) {
      message.error(problem);
      return;
    }
    await postApiProV1Block({
      kb_id: kb.id!,
      block_words: data.block_words,
    });

    message.success('保存成功');
    setIsEdit(false);
  });

  useEffect(() => {
    if (!kb.id || !enabled) return;
    let stale = false; // another knowledge base was opened meanwhile
    setLoaded(false);
    setIsEdit(false);
    setValue('block_words', []);
    getApiProV1Block({ kb_id: kb.id! })
      .then(res => {
        if (stale) return;
        setValue('block_words', res.words || []);
        setLoaded(true);
      })
      .catch(() => {}); // the request client showed why
    return () => {
      stale = true;
    };
  }, [kb.id, enabled]);

  return (
    <SettingCardItem title='内容合规' isEdit={isEdit} onSubmit={onSubmit}>
      <FormItem
        vertical
        permission={enabled ? undefined : BUSINESS_VERSION_PERMISSION}
        label='屏蔽 AI 问答中的关键字'
      >
        <Controller
          control={control}
          name='block_words'
          render={({ field }) => (
            <Autocomplete
              {...field}
              multiple
              freeSolo
              disabled={!loaded}
              inputValue={questionInputValue}
              options={[]}
              fullWidth
              onInputChange={(_, value) => {
                setQuestionInputValue(value);
              }}
              onChange={(_, newValue) => {
                setIsEdit(true);

                field.onChange(
                  addBlockWords([], (newValue as string[]).join('\n')),
                );
              }}
              renderInput={params => (
                <TextField
                  {...params}
                  placeholder='屏蔽 AI 问答中的关键字，可输入多个，回车确认；粘贴多行时一行一个'
                  variant='outlined'
                  onPaste={e => {
                    const text = e.clipboardData.getData('text');
                    if (!/[\r\n]/.test(text.trim())) return;
                    // the input has a single line and would join the words
                    e.preventDefault();
                    setIsEdit(true);
                    field.onChange(addBlockWords(field.value, text));
                  }}
                  onBlur={() => {
                    // 失去焦点时自动添加当前输入的值
                    const trimmedValue = questionInputValue.trim();
                    if (trimmedValue && !field.value.includes(trimmedValue)) {
                      setIsEdit(true);
                      field.onChange([...field.value, trimmedValue]);
                      setQuestionInputValue('');
                    }
                  }}
                />
              )}
            />
          )}
        />
      </FormItem>
      <StyledNote>
        只作用于 AI 问答：提问包含这些词时不回答，也不会随后面的追问发给
        AI；回答中出现时逐字替换为“🚫”。不过滤搜索、评论和文档内容。
        按原文匹配，区分大小写和全角、半角，需要时请都加上。
      </StyledNote>
      <StyledNote>
        现在有 {words.length} 个，最多 {MAX_BLOCK_WORDS} 个，每个最多{' '}
        {MAX_BLOCK_WORD_LENGTH}{' '}
        个字。保存后，新的提问立即按新的词表处理；词越短越容易误伤正常的回答。
      </StyledNote>
    </SettingCardItem>
  );
};

const CopyForm = ({
  data,
  refresh,
}: {
  data?: DomainAppDetailResp;
  refresh: () => void;
}) => {
  const { kb_id } = useAppSelector(state => state.config);
  // implemented by this repository (IMPLEMENTED_FEATURES), not tied to the
  // license edition
  const enabled = useFeatureValueSupported('contentNoCopy');
  const [isEdit, setIsEdit] = useState(false);
  const { control, handleSubmit, setValue } = useForm({
    defaultValues: {
      copy_setting: data ? copyValue(data.settings?.copy_setting) : null,
    },
  });

  const handleSaveWatermark = handleSubmit(values => {
    if (!data?.id || values.copy_setting === null) return;
    putApiV1App(
      { id: data.id },
      {
        kb_id,
        settings: {
          ...data?.settings,
          copy_setting: values.copy_setting,
        },
      },
    ).then(() => {
      refresh();
      message.success('保存成功');
      setIsEdit(false);
    });
  });

  useEffect(() => {
    if (!data) return;
    setValue('copy_setting', copyValue(data.settings?.copy_setting));
  }, [data]);

  return (
    <SettingCardItem
      title='内容复制'
      isEdit={isEdit}
      onSubmit={handleSaveWatermark}
    >
      <FormItem
        label='限制复制'
        permission={enabled ? undefined : BUSINESS_VERSION_PERMISSION}
      >
        <Controller
          control={control}
          name='copy_setting'
          render={({ field }) => (
            <RadioGroup
              row
              {...field}
              onChange={e => {
                setIsEdit(true);
                field.onChange(e.target.value);
              }}
            >
              <FormControlLabel
                value={ConstsCopySetting.CopySettingNone}
                control={<Radio size='small' />}
                label={<StyledRadioLabel>不做限制</StyledRadioLabel>}
              />
              <FormControlLabel
                value={ConstsCopySetting.CopySettingAppend}
                control={<Radio size='small' />}
                label={<StyledRadioLabel>追加来源</StyledRadioLabel>}
              />

              <FormControlLabel
                value={ConstsCopySetting.CopySettingDisabled}
                control={<Radio size='small' />}
                label={<StyledRadioLabel>禁止复制</StyledRadioLabel>}
              />
            </RadioGroup>
          )}
        />
      </FormItem>
      <StyledNote>
        只作用于前台的文档正文和 AI
        回答（文档页、问答窗口、网页挂件、移动端问答页），不影响访客在评论框、提问框里复制自己的输入。“追加来源”会在复制的内容末尾附上页面地址；“禁止复制”同时隐藏
        AI 回答和代码块的复制按钮。
      </StyledNote>
      <StyledNote>{PROTECTION_LIMITS}</StyledNote>
    </SettingCardItem>
  );
};

const CardSecurity = ({
  data,
  kb,
  refresh,
}: {
  data?: DomainAppDetailResp;
  kb: DomainKnowledgeBaseDetail;
  refresh: () => void;
}) => {
  return (
    <Box
      sx={{
        width: 1000,
        margin: 'auto',
        pb: 4,
      }}
    >
      <WatermarkForm data={data} refresh={refresh} />
      <CopyForm data={data} refresh={refresh} />
      {isFeatureImplemented('fileAccess') && <FileAccessForm />}
      <KeywordsForm kb={kb} />
    </Box>
  );
};

export default CardSecurity;
