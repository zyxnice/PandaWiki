import {
  DomainAppDetailResp,
  DomainKnowledgeBaseDetail,
} from '@/request/types';
import { useAppSelector } from '@/store';
import {
  isFeatureImplemented,
  PROFESSION_VERSION_PERMISSION,
} from '@/constant/version';
import {
  Box,
  Chip,
  FormControlLabel,
  Radio,
  RadioGroup,
  styled,
  TextField,
} from '@mui/material';

import { getApiV1AppDetail, putApiV1App } from '@/request/App';
import { message } from '@ctzhian/ui';
import Autocomplete from '@mui/material/Autocomplete';
import { useEffect, useState } from 'react';
import { Controller, useForm } from 'react-hook-form';
import { FormItem, SettingCardItem } from './Common';

interface CardCommentProps {
  kb: DomainKnowledgeBaseDetail;
}

const StyledRadioLabel = styled(Box)(({ theme }) => ({
  width: 100,
}));

const DocumentComments = ({
  data,
  refresh,
}: {
  data: DomainAppDetailResp;
  refresh: () => void;
}) => {
  const { kb_id } = useAppSelector(state => state.config);
  const [isEdit, setIsEdit] = useState(false);
  const { control, handleSubmit, setValue } = useForm({
    defaultValues: {
      is_open: 0,
      moderation_enable: 0,
    },
  });

  useEffect(() => {
    // @ts-expect-error 忽略类型错误
    setValue('is_open', +data?.settings?.web_app_comment_settings?.is_enable);

    setValue(
      'moderation_enable',
      // @ts-expect-error 忽略类型错误
      +data?.settings?.web_app_comment_settings?.moderation_enable,
    );
  }, [data]);

  const onSubmit = handleSubmit(formData => {
    putApiV1App(
      { id: data.id! },
      {
        kb_id,
        settings: {
          ...data.settings,
          web_app_comment_settings: {
            ...data.settings?.web_app_comment_settings,
            is_enable: Boolean(formData.is_open),
            moderation_enable: Boolean(formData.moderation_enable),
          },
        },
      },
    ).then(() => {
      message.success('保存成功');
      setIsEdit(false);
      refresh();
    });
  });
  return (
    <SettingCardItem title='文档评论' isEdit={isEdit} onSubmit={onSubmit}>
      <FormItem label='文档评论'>
        <Controller
          control={control}
          name='is_open'
          render={({ field }) => (
            <RadioGroup
              row
              {...field}
              onChange={e => {
                setIsEdit(true);
                field.onChange(+e.target.value as 1 | 0);
              }}
            >
              <FormControlLabel
                value={1}
                control={<Radio size='small' />}
                label={<StyledRadioLabel>启用</StyledRadioLabel>}
              />
              <FormControlLabel
                value={0}
                control={<Radio size='small' />}
                label={<StyledRadioLabel>禁用</StyledRadioLabel>}
              />
            </RadioGroup>
          )}
        />
      </FormItem>
      <FormItem
        label='评论审核'
        tooltip='启用后，新评论通过审核才会在前台显示。审核在“反馈 - 文档评论”中进行；关闭后，之前待审核和已拒绝的评论仍不显示。'
      >
        <Controller
          control={control}
          name='moderation_enable'
          render={({ field }) => (
            <RadioGroup
              row
              {...field}
              onChange={e => {
                setIsEdit(true);
                field.onChange(+e.target.value as 1 | 0);
              }}
            >
              <FormControlLabel
                value={1}
                control={<Radio size='small' />}
                label={<StyledRadioLabel>启用</StyledRadioLabel>}
              />
              <FormControlLabel
                value={0}
                control={<Radio size='small' />}
                label={<StyledRadioLabel>禁用</StyledRadioLabel>}
              />
            </RadioGroup>
          )}
        />
      </FormItem>
    </SettingCardItem>
  );
};

const AI_FEEDBACK_OPTIONS = ['内容不准确', '答非所问', '其他'];

const AIQuestion = ({
  data,
  refresh,
}: {
  data: DomainAppDetailResp;
  refresh: () => void;
}) => {
  const [isEdit, setIsEdit] = useState(false);
  const { kb_id } = useAppSelector(state => state.config);
  const { control, handleSubmit, setValue } = useForm({
    defaultValues: {
      is_enabled: true,
      ai_feedback_type: [],
      disclaimer: '',
    },
  });
  const [inputValue, setInputValue] = useState('');

  const onSubmit = handleSubmit(formData => {
    putApiV1App(
      { id: data.id! },
      {
        kb_id,
        settings: {
          ...data.settings,
          ai_feedback_settings: {
            is_enabled: formData.is_enabled,
            ai_feedback_type: formData.ai_feedback_type,
          },
          disclaimer_settings: {
            content: formData.disclaimer,
          },
        },
      },
    ).then(() => {
      message.success('保存成功');
      setIsEdit(false);
      refresh();
    });
  });

  useEffect(() => {
    setValue(
      'is_enabled',
      data.settings?.ai_feedback_settings?.is_enabled ?? true,
    );

    setValue(
      'ai_feedback_type',
      // @ts-expect-error 忽略类型错误
      data.settings?.ai_feedback_settings?.ai_feedback_type || [],
    );
    setValue(
      'disclaimer',
      data.settings?.disclaimer_settings?.content as string,
    );
  }, [data]);

  return (
    <SettingCardItem title='AI 问答评价' isEdit={isEdit} onSubmit={onSubmit}>
      <FormItem label='AI 问答评价'>
        <Controller
          control={control}
          name='ai_feedback_type'
          render={({ field }) => (
            <Autocomplete
              {...field}
              multiple
              freeSolo
              fullWidth
              options={AI_FEEDBACK_OPTIONS}
              inputValue={inputValue}
              onInputChange={(_, newInputValue) => setInputValue(newInputValue)}
              onChange={(_, newValue) => {
                setIsEdit(true);
                const newValues = [...new Set(newValue as string[])];
                field.onChange(newValues);
              }}
              renderValue={(value, getTagProps) => {
                return value.map((option, index: number) => {
                  return (
                    <Chip
                      variant='outlined'
                      size='small'
                      label={<Box sx={{ fontSize: '12px' }}>{option}</Box>}
                      {...getTagProps({ index })}
                      key={index}
                    />
                  );
                });
              }}
              renderInput={params => (
                <TextField
                  {...params}
                  size='small'
                  placeholder='选择或输入评价，可多选，回车确认'
                  variant='outlined'
                />
              )}
            />
          )}
        />
      </FormItem>
      <FormItem label='评价开关'>
        <Controller
          control={control}
          name='is_enabled'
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
        />{' '}
      </FormItem>
      <FormItem
        label='免责声明'
        tooltip='显示在前台每条 AI 回答的下方，留空时使用默认文字。'
      >
        <Controller
          control={control}
          name='disclaimer'
          render={({ field }) => (
            <TextField
              {...field}
              fullWidth
              value={field.value || ''}
              placeholder='本回答由 PandaWiki 基于 AI 生成，仅供参考。'
              onChange={e => {
                setIsEdit(true);
                field.onChange(e.target.value);
              }}
            ></TextField>
          )}
        />
      </FormItem>
    </SettingCardItem>
  );
};

const DocumentContribution = ({
  kb,
  data,
  refresh,
}: {
  kb: DomainKnowledgeBaseDetail;
  data: DomainAppDetailResp;
  refresh: () => void;
}) => {
  const [isEdit, setIsEdit] = useState(false);
  const { kb_id } = useAppSelector(state => state.config);
  const { control, handleSubmit, setValue } = useForm({
    defaultValues: {
      is_enable: false,
    },
  });

  const onSubmit = handleSubmit(formData => {
    putApiV1App(
      { id: data.id! },
      {
        kb_id,
        settings: {
          ...data.settings,
          contribute_settings: {
            is_enable: formData.is_enable,
          },
        },
      },
    ).then(() => {
      message.success('保存成功');
      setIsEdit(false);
      refresh();
    });
  });

  useEffect(() => {
    setValue(
      'is_enable',
      // @ts-expect-error 忽略类型错误
      data?.settings?.contribute_settings?.is_enable,
    );
  }, [data]);

  const { enterprise_auth, simple_auth } = kb.access_settings || {};
  const hasLogin = !!enterprise_auth?.enabled || !!simple_auth?.enabled;

  return (
    <SettingCardItem title='文档贡献' isEdit={isEdit} onSubmit={onSubmit}>
      <FormItem
        label='文档贡献'
        tooltip='开启后，登录的读者可以提交新文档，或对能打开的文档提交修改。提交内容在“贡献”页审核，采纳后只写入草稿'
        permission={
          isFeatureImplemented('contribute')
            ? undefined
            : PROFESSION_VERSION_PERMISSION
        }
      >
        <Controller
          control={control}
          name='is_enable'
          render={({ field }) => (
            <RadioGroup
              row
              {...field}
              value={field.value}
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
      <Box
        sx={{
          fontSize: 12,
          color: hasLogin ? 'text.tertiary' : 'warning.main',
        }}
      >
        {hasLogin
          ? '读者登录后才能投稿。'
          : '投稿必须登录：这个知识库没有开启登录，打开这个开关也不能投稿，前台不显示入口。请先在“访问控制”里开启登录。'}
      </Box>
    </SettingCardItem>
  );
};

/**
 * Readers' feedback on documents (off by default); not the feedback on AI
 * answers above.
 */
const DocumentFeedback = ({
  data,
  refresh,
}: {
  data: DomainAppDetailResp;
  refresh: () => void;
}) => {
  const [isEdit, setIsEdit] = useState(false);
  const { kb_id } = useAppSelector(state => state.config);
  // the field is also the name of the radio inputs, which must differ from
  // the ones of the other cards on this page (is_enabled, is_enable)
  const { control, handleSubmit, setValue } = useForm({
    defaultValues: { document_feedback_is_enabled: false },
  });

  const onSubmit = handleSubmit(formData => {
    putApiV1App(
      { id: data.id! },
      {
        kb_id,
        settings: {
          ...data.settings,
          document_feedback_is_enabled: formData.document_feedback_is_enabled,
        },
      },
    ).then(() => {
      message.success('保存成功');
      setIsEdit(false);
      refresh();
    });
  });

  useEffect(() => {
    setValue(
      'document_feedback_is_enabled',
      data.settings?.document_feedback_is_enabled === true,
    );
  }, [data]);

  return (
    <SettingCardItem title='文档反馈' isEdit={isEdit} onSubmit={onSubmit}>
      <FormItem
        label='文档反馈'
        tooltip='启用后，读者可以在文档页对这篇文档提意见（内容有误、看不懂等），在“反馈 - 文档反馈”中查看。与 AI 问答评价无关。'
      >
        <Controller
          control={control}
          name='document_feedback_is_enabled'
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
    </SettingCardItem>
  );
};

const CardFeedback = ({ kb }: CardCommentProps) => {
  const [info, setInfo] = useState<DomainAppDetailResp | null>(null);

  const getInfo = async () => {
    const res = await getApiV1AppDetail({ kb_id: kb.id!, type: '1' });
    setInfo(res);
  };

  useEffect(() => {
    getInfo();
  }, [kb]);

  if (!info) return <></>;

  return (
    <Box
      sx={{
        width: 1000,
        margin: 'auto',
        pb: 4,
      }}
    >
      <AIQuestion data={info} refresh={getInfo} />
      <DocumentComments data={info} refresh={getInfo} />
      {isFeatureImplemented('documentFeedback') && (
        <DocumentFeedback data={info} refresh={getInfo} />
      )}
      {isFeatureImplemented('contribute') && (
        <DocumentContribution kb={kb} data={info} refresh={getInfo} />
      )}
    </Box>
  );
};

export default CardFeedback;
