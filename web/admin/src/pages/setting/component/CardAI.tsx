import { getApiProV1Prompt, putApiProV1Prompt } from '@/request/pro/Prompt';
import { DomainKnowledgeBaseDetail } from '@/request/types';
import { PROFESSION_VERSION_PERMISSION } from '@/constant/version';
import { useFeatureValueSupported } from '@/hooks';
import { message, Modal } from '@ctzhian/ui';
import VersionMask from '@/components/VersionMask';
import {
  Box,
  FormControlLabel,
  RadioGroup,
  Radio,
  TextField,
  styled,
} from '@mui/material';
import { useEffect, useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { FormItem, SettingCardItem } from './Common';
import { DomainPrompt } from '@/request/pro/types';

interface CardAIProps {
  kb: DomainKnowledgeBaseDetail;
}

const StyledRadioLabel = styled(Box)(({ theme }) => ({
  width: 100,
}));

const StyledNote = styled('div')(({ theme }) => ({
  fontSize: 12,
  lineHeight: '20px',
  color: theme.palette.text.tertiary,
}));

/** The form values of a prompt setting as the backend returned it. */
const formValues = (res: DomainPrompt) => ({
  content: res.content || '',
  summary_content: res.summary_content || '',
  enable_preset: res.enable_preset ?? false,
  enable_preset_auto_language: res.enable_preset_auto_language ?? true,
  enable_preset_general_info: res.enable_preset_general_info ?? true,
  enable_preset_reference: res.enable_preset_reference ?? true,
});

const CardAI = ({ kb }: CardAIProps) => {
  const [isEdit, setIsEdit] = useState(false);
  // implemented by this repository (IMPLEMENTED_FEATURES), not tied to the
  // license edition
  const enabled = useFeatureValueSupported('customAIPrompt');
  // the stored setting; saving replaces all of it, so nothing is saved
  // before it was read
  const [saved, setSaved] = useState<ReturnType<typeof formValues>>();

  const { control, handleSubmit, setValue, reset, watch } = useForm({
    defaultValues: {
      content: '',
      summary_content: '',
      enable_preset: false,
      enable_preset_auto_language: true,
      enable_preset_general_info: true,
      enable_preset_reference: true,
    },
  });

  const enable_preset = watch('enable_preset');

  const onSubmit = handleSubmit(async data => {
    if (!saved) return;
    const res = await putApiProV1Prompt({ kb_id: kb.id!, ...data });
    // an emptied prompt comes back as the default one
    const values = formValues(res);
    reset(values);
    setSaved(values);
    message.success('保存成功');
    setIsEdit(false);
  });

  useEffect(() => {
    if (!kb.id || !enabled) return;
    let stale = false; // another knowledge base was opened meanwhile
    setSaved(undefined);
    setIsEdit(false);
    getApiProV1Prompt({ kb_id: kb.id! })
      .then(res => {
        if (stale) return;
        const values = formValues(res);
        reset(values);
        setSaved(values);
      })
      .catch(() => {}); // the request client showed why
    return () => {
      stale = true;
    };
  }, [kb.id, enabled]);

  const onResetPrompt = (type: 'content' | 'summary_content' = 'content') => {
    Modal.confirm({
      title: '提示',
      content: `确定要重置为默认${type === 'content' ? '智能问答' : '智能摘要'}提示词吗？`,
      onOk: () => {
        if (!saved) return;
        // only this prompt: changes of the others that are not saved yet
        // stay in the form and are not saved along with it
        putApiProV1Prompt({ kb_id: kb.id!, ...saved, [type]: '' }).then(res => {
          const values = formValues(res);
          setValue(type, values[type]);
          setSaved(values);
          message.success('重置成功');
        });
      },
    });
  };

  return (
    <Box
      sx={{
        width: 1000,
        margin: 'auto',
        pb: 4,
      }}
    >
      <SettingCardItem title='智能问答' isEdit={isEdit} onSubmit={onSubmit}>
        <VersionMask
          permission={enabled ? undefined : PROFESSION_VERSION_PERMISSION}
        >
          <FormItem label='智能问答提示词'>
            <Controller
              control={control}
              name='enable_preset'
              render={({ field }) => (
                <RadioGroup
                  row
                  {...field}
                  onChange={e => {
                    setIsEdit(true);
                    field.onChange(e.target.value === 'true');
                  }}
                >
                  <FormControlLabel
                    value={false}
                    control={<Radio size='small' />}
                    label={<StyledRadioLabel>自定义</StyledRadioLabel>}
                  />
                  <FormControlLabel
                    value={true}
                    control={<Radio size='small' />}
                    label={<StyledRadioLabel>通用配置</StyledRadioLabel>}
                  />
                </RadioGroup>
              )}
            />
          </FormItem>

          {!enable_preset ? (
            <FormItem
              vertical
              extra={
                <Box
                  sx={{
                    fontSize: 12,
                    color: 'primary.main',
                    display: 'block',
                    cursor: 'pointer',
                  }}
                  onClick={() => onResetPrompt('content')}
                >
                  重置为默认提示词
                </Box>
              }
              label=''
            >
              <Controller
                control={control}
                name='content'
                render={({ field }) => (
                  <TextField
                    {...field}
                    fullWidth
                    disabled={!saved}
                    multiline
                    rows={20}
                    placeholder='智能问答提示词'
                    onChange={e => {
                      field.onChange(e.target.value);
                      setIsEdit(true);
                    }}
                  />
                )}
              />
              <StyledNote sx={{ mt: 1 }}>
                访客的问题、检索到的文档和当天日期会自动附在提示词后面发给
                AI，提示词里不用再写。默认提示词里 {'{用户的问题}'}、
                {'{文档内容}'}{' '}
                这类单花括号只是给模型看的格式示意，不会被替换；真正会被替换的只有下面这些变量，需要在提示词中间引用时再写：
                {'{{.Question}}'}（访客的问题）、{'{{.Documents}}'}
                （检索到的文档）、{
                  '{{.CurrentDate}}'
                }（当天日期）。要原样写出 {'{{'} 请写成 {'{{"{{"}}'}。最多 10000
                个字，清空后保存即恢复默认；保存时会试着生成一次，写法有误会提示在第几行。
              </StyledNote>
            </FormItem>
          ) : (
            <>
              <FormItem label='自动匹配语言回复'>
                <Controller
                  control={control}
                  name='enable_preset_auto_language'
                  render={({ field }) => (
                    <RadioGroup
                      row
                      {...field}
                      onChange={e => {
                        setIsEdit(true);
                        field.onChange(e.target.value === 'true');
                      }}
                    >
                      <FormControlLabel
                        value={true}
                        control={<Radio size='small' />}
                        label={<StyledRadioLabel>启用</StyledRadioLabel>}
                      />
                      <FormControlLabel
                        value={false}
                        control={<Radio size='small' />}
                        label={<StyledRadioLabel>禁用</StyledRadioLabel>}
                      />
                    </RadioGroup>
                  )}
                />
              </FormItem>
              <FormItem label='结合通用知识补充回答'>
                <Controller
                  control={control}
                  name='enable_preset_general_info'
                  render={({ field }) => (
                    <RadioGroup
                      row
                      {...field}
                      onChange={e => {
                        setIsEdit(true);
                        field.onChange(e.target.value === 'true');
                      }}
                    >
                      <FormControlLabel
                        value={true}
                        control={<Radio size='small' />}
                        label={<StyledRadioLabel>启用</StyledRadioLabel>}
                      />
                      <FormControlLabel
                        value={false}
                        control={<Radio size='small' />}
                        label={<StyledRadioLabel>禁用</StyledRadioLabel>}
                      />
                    </RadioGroup>
                  )}
                />
              </FormItem>
              <FormItem label='回答中显示引用来源'>
                <Controller
                  control={control}
                  name='enable_preset_reference'
                  render={({ field }) => (
                    <RadioGroup
                      row
                      {...field}
                      onChange={e => {
                        setIsEdit(true);
                        field.onChange(e.target.value === 'true');
                      }}
                    >
                      <FormControlLabel
                        value={true}
                        control={<Radio size='small' />}
                        label={<StyledRadioLabel>启用</StyledRadioLabel>}
                      />
                      <FormControlLabel
                        value={false}
                        control={<Radio size='small' />}
                        label={<StyledRadioLabel>禁用</StyledRadioLabel>}
                      />
                    </RadioGroup>
                  )}
                />
              </FormItem>
            </>
          )}
          <FormItem
            vertical
            extra={
              <Box
                sx={{
                  fontSize: 12,
                  color: 'primary.main',
                  display: 'block',
                  cursor: 'pointer',
                }}
                onClick={() => onResetPrompt('summary_content')}
              >
                重置为默认提示词
              </Box>
            }
            label='智能摘要提示词'
          >
            <Controller
              control={control}
              name='summary_content'
              render={({ field }) => (
                <TextField
                  {...field}
                  fullWidth
                  disabled={!saved}
                  multiline
                  rows={5}
                  placeholder='智能摘要提示词'
                  onChange={e => {
                    field.onChange(e.target.value);
                    setIsEdit(true);
                  }}
                />
              )}
            />
            <StyledNote sx={{ mt: 1 }}>
              用于生成文档摘要，原样发给 AI，不支持变量。最多 5000
              个字，清空后保存即恢复默认。
            </StyledNote>
          </FormItem>
        </VersionMask>

        {/* <FormItem vertical label='连续提问时间间隔（敬请期待）'>
          <Controller
            control={control}
            name='interval'
            render={({ field }) => (
              <Slider
                {...field}
                disabled
                valueLabelDisplay='auto'
                min={200}
                max={300}
                step={5}
                sx={{
                  width: 432,
                  '& .MuiSlider-thumb': {
                    width: 16,
                    height: 16,
                    borderRadius: '50%',
                    backgroundColor: '#fff',
                    border: '2px solid currentColor',
                    '&:focus, &:hover, &.Mui-active, &.Mui-focusVisible': {
                      boxShadow: 'inherit',
                    },
                    '&::before': {
                      display: 'none',
                    },
                  },
                  '& .MuiSlider-track': {
                    bgcolor: 'primary.main',
                  },
                  '& .MuiSlider-rail': {
                    bgcolor: 'text.disabled',
                  },
                  '& .MuiSlider-valueLabel': {
                    lineHeight: 1.2,
                    fontSize: 12,
                    fontWeight: 'bold',
                    background: 'unset',
                    p: 0,
                    width: 24,
                    height: 24,
                    borderRadius: '50% 50% 50% 0',
                    bgcolor: 'primary.main',
                    transformOrigin: 'bottom left',
                    transform: 'translate(50%, -100%) rotate(-45deg) scale(0)',
                    '&::before': { display: 'none' },
                    '&.MuiSlider-valueLabelOpen': {
                      transform:
                        'translate(50%, -100%) rotate(-45deg) scale(1)',
                    },
                    '& > *': {
                      transform: 'rotate(45deg)',
                    },
                  },
                }}
                onChange={(e, value) => {
                  field.onChange(+value);
                  setIsEdit(true);
                }}
              />
            )}
          />
        </FormItem> */}
      </SettingCardItem>
    </Box>
  );
};

export default CardAI;
