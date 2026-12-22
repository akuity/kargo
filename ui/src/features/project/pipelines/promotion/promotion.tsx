import {
  faFileCode,
  faHourglassEnd,
  faRefresh,
  faStopCircle,
  faUndo
} from '@fortawesome/free-solid-svg-icons';
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome';
import {
  Alert,
  Button,
  Descriptions,
  DescriptionsProps,
  Drawer,
  Empty,
  Flex,
  message,
  Modal,
  Typography
} from 'antd';
import { formatDistanceToNow } from 'date-fns';
import { useContext, useMemo, useState } from 'react';
import { Link, generatePath, useLocation } from 'react-router-dom';
import { stringify } from 'yaml';

import { paths } from '@ui/config/paths';
import { ColorContext } from '@ui/context/colors';
import { LoadingState } from '@ui/features/common';
import YamlEditor from '@ui/features/common/code-editor/yaml-editor-lazy';
import { ModalComponentProps } from '@ui/features/common/modal/modal-context';
import { PromotionStatusIcon } from '@ui/features/common/promotion-status/promotion-status-icon';
import {
  getPromotionStatusPhase,
  isPromotionPhaseTerminal,
  isPromotionRetryable
} from '@ui/features/common/promotion-status/utils';
import { getAlias, getShortFreightLabel } from '@ui/features/common/utils';
import { useDictionaryContext } from '@ui/features/project/pipelines/context/dictionary-context';
import { PromotionProgress } from '@ui/features/stage/promotion-progress';
import { PromotionSteps } from '@ui/features/stage/promotion-steps';
import {
  canAbortPromotion,
  getPromotionDurationMs,
  getPromotionStartedAt,
  hasAbortRequest
} from '@ui/features/stage/utils/promotion';
import { formatStepDuration } from '@ui/features/stage/utils/step-duration';
import {
  useAbortPromotion,
  useGetPromotion,
  usePromoteToStage,
  useRefreshStage
} from '@ui/gen/api/v2/core/core';
import { Freight, Promotion as TPromotion } from '@ui/gen/api/v2/models';
import { parseDate } from '@ui/utils/dates';

import { FreightArtifactList } from '../freight/freight-artifact-list';
import { getFreightDiscoveredAt } from '../freight/get-freight-discovered-at';
import { WarehouseIcon } from '../warehouse-icon';

import {
  createdPromotionRetryDelay,
  isCreatedPromotion,
  shouldRetryCreatedPromotion
} from './created-promotion';
import { getPromotionActor } from './get-promotion-actor';
import { getPromotionStage } from './get-promotion-stage';
import { useNavigatePromotion } from './use-navigate-promotion';
import { useWatchPromotion } from './use-watch-promotion';

type PromotionProps = ModalComponentProps & {
  promotionId: string;
  project: string;
};

// PromotionTitle says what the Promotion moves and where to.
const PromotionTitle = (props: { promotion?: TPromotion; freight?: Freight }) => {
  const freightName = props.promotion?.spec?.freight;
  const stage = props.promotion?.spec?.stage;
  const target = props.promotion?.spec?.target;

  if (!freightName || !stage) {
    return <>Promotion</>;
  }

  const word = (text: string) => (
    <Typography.Text type='secondary' className='font-normal'>
      {text}
    </Typography.Text>
  );

  return (
    <Flex gap={6} align='baseline' wrap>
      {word('Promote')}
      <span>{getAlias(props.freight) || getShortFreightLabel(freightName)}</span>
      {word('to')}
      {/* A Promotion with a Target promotes to it, governed by its Stage. */}
      <span>{target || stage}</span>
      {target && (
        <>
          {word('via')}
          <span>{stage}</span>
        </>
      )}
    </Flex>
  );
};

const Content = (props: { promotion: TPromotion; freight?: Freight }) => {
  const navigate = useNavigatePromotion();
  const colorContext = useContext(ColorContext);
  const promotionDescriptions: DescriptionsProps['items'] = [];
  const [activeStepKeys, setActiveStepKeys] = useState<string[]>([]);

  const abortPromotionMutation = useAbortPromotion({
    mutation: {
      onSuccess: () =>
        // Abort promotion annotates the Promotion resource and then controller acts
        message.success({
          content: `Abort Promotion ${promotion.metadata?.name} requested successfully.`
        })
    }
  });

  const promoteMutation = usePromoteToStage({
    mutation: {
      onSuccess(data) {
        navigate(props.promotion?.metadata?.namespace, data.data?.metadata?.name);
      }
    }
  });

  const promotion = props.promotion;
  const affiliatedStage = getPromotionStage(promotion);

  const onRetryPromotion = () => {
    const stage = affiliatedStage || '';
    const project = props.promotion?.metadata?.namespace || '';
    const freight = promotion?.spec?.freight;

    promoteMutation.mutate({
      stage,
      project,
      data: {
        freight
      }
    });
  };

  const promotionStatusPhase = getPromotionStatusPhase(promotion);
  const isPromotionTerminal = isPromotionPhaseTerminal(promotionStatusPhase);
  const canRetry = isPromotionRetryable(promotionStatusPhase);
  const isAbortRequestPending = hasAbortRequest(promotion) && !isPromotionTerminal;

  const freight = props.freight;

  if (isAbortRequestPending && promotion?.status) {
    promotion.status.message = 'Promotion Abort Request is in Queue';
  }

  promotionDescriptions.push({
    label: 'status',
    children: (
      <Flex align='center' gap={8}>
        <PromotionStatusIcon
          status={promotion?.status}
          color={isAbortRequestPending ? 'red' : ''}
        />
        <span>{promotion?.status?.phase}</span>

        {canRetry && (
          <Button
            loading={promoteMutation.isPending}
            size='small'
            icon={<FontAwesomeIcon icon={faUndo} />}
            onClick={onRetryPromotion}
          >
            Retry
          </Button>
        )}
      </Flex>
    )
  });

  promotionDescriptions.push({
    label: 'created by',
    children: getPromotionActor(promotion)
  });

  const promotionStartTime = parseDate(promotion?.metadata?.creationTimestamp);

  if (promotionStartTime) {
    promotionDescriptions.push({
      label: 'start time',
      children: (
        <span title={promotionStartTime.toString()}>
          {formatDistanceToNow(promotionStartTime, { addSuffix: true })}
        </span>
      )
    });
  }

  const promotionDurationMs = getPromotionDurationMs(promotion);

  if (isPromotionTerminal && promotionDurationMs !== undefined) {
    promotionDescriptions.push({
      label: 'duration',
      children: (
        <span
          className='tabular-nums'
          title={`Started ${getPromotionStartedAt(promotion)}\nFinished ${promotion.status?.finishedAt}`}
        >
          {formatStepDuration(promotionDurationMs)}
        </span>
      )
    });
  }

  // The Freight is only at hand while the pipeline lists it; the reference the
  // Promotion recorded when it started carries the same origin and artifacts
  // without it.
  const freightSource = freight || promotion?.status?.freight;
  const originName = freightSource?.origin?.name;

  if (originName) {
    promotionDescriptions.push({
      label: 'origin',
      children: (
        <span className='inline-flex items-center gap-1.5'>
          <WarehouseIcon color={colorContext?.warehouseColorMap?.[originName]} />
          {originName}
        </span>
      )
    });
  }

  const freightName = promotion?.spec?.freight;

  if (freightName) {
    const freightDiscoveredAt = getFreightDiscoveredAt(freight);

    promotionDescriptions.push({
      label: 'freight',
      children: (
        <Flex align='baseline' gap={8} wrap>
          {/* The freight drawer opens only on Freight the pipeline lists, so
              a link to any other would close this drawer and open nothing. */}
          {freight ? (
            <Link
              to={generatePath(paths.freight, {
                name: promotion?.metadata?.namespace,
                freightName
              })}
            >
              {getAlias(freight) || freightName}
            </Link>
          ) : (
            <span>{freightName}</span>
          )}
          {freightDiscoveredAt && (
            <Typography.Text
              type='secondary'
              className='text-xs'
              title={freightDiscoveredAt.toString()}
            >
              discovered {formatDistanceToNow(freightDiscoveredAt, { addSuffix: true })}
            </Typography.Text>
          )}
        </Flex>
      )
    });
  }

  if (freightSource) {
    promotionDescriptions.push({
      label: 'artifacts',
      children: (
        <Flex wrap gap={4} align='center'>
          <FreightArtifactList freight={freightSource} />
        </Flex>
      )
    });
  }

  const confirmAbortRequest = () =>
    Modal.confirm({
      width: '656px',
      icon: <FontAwesomeIcon icon={faStopCircle} className='text-lg text-red-500 mr-5' />,
      title: 'Abort Promotion Request',
      onOk: () =>
        abortPromotionMutation.mutate({
          project: promotion?.metadata?.namespace || '',
          promotion: promotion?.metadata?.name || ''
        }),
      okText: 'Abort',
      okButtonProps: {
        danger: true
      },
      content: (
        <Descriptions
          size='small'
          className='mt-2'
          column={1}
          bordered
          items={[
            {
              key: 'name',
              label: 'Name',
              children: promotion.metadata?.name
            },
            {
              key: 'date',
              label: 'Start Date',
              children: new Date(promotion.metadata?.creationTimestamp || '')?.toString()
            }
          ]}
        />
      )
    });

  return (
    <>
      <PromotionProgress
        promotion={promotion}
        onCurrentStepClick={(key) => {
          setActiveStepKeys((keys) => (keys.includes(key) ? keys : [...keys, key]));
          document
            .getElementById(`promotion-entry-${key}`)
            ?.scrollIntoView({ behavior: 'smooth', block: 'start' });
        }}
        extra={
          canAbortPromotion(promotion) && (
            <Button
              danger
              size='small'
              onClick={confirmAbortRequest}
              loading={abortPromotionMutation.isPending}
              disabled={isAbortRequestPending}
              icon={
                <FontAwesomeIcon
                  icon={isAbortRequestPending ? faHourglassEnd : faStopCircle}
                  className='text-xs'
                />
              }
            >
              {isAbortRequestPending ? 'Abort requested' : 'Abort'}
            </Button>
          )
        }
      />
      <Descriptions
        className='mb-5'
        column={2}
        size='small'
        bordered
        items={promotionDescriptions}
      />

      <div className='mt-5 mb-5'>
        <PromotionSteps
          promotion={promotion}
          activeKeys={activeStepKeys}
          setActiveKeys={setActiveStepKeys}
        />
      </div>
    </>
  );
};

export const Promotion = (props: PromotionProps) => {
  const location = useLocation();
  const justCreated = isCreatedPromotion(location.state, props.promotionId);

  const getPromotionQuery = useGetPromotion(props.project, props.promotionId, {
    query: justCreated
      ? {
          retry: shouldRetryCreatedPromotion,
          retryDelay: createdPromotionRetryDelay,
          meta: { silent404: true }
        }
      : undefined
  });
  const promotion = getPromotionQuery.data?.data;
  const affiliatedStage = promotion && getPromotionStage(promotion);
  const [yamlOpen, setYamlOpen] = useState(false);

  const dictionaryContext = useDictionaryContext();
  const freight = dictionaryContext?.freightById?.[promotion?.spec?.freight || ''];

  const refreshStageMutation = useRefreshStage();

  useWatchPromotion(props.project, props.promotionId, !!promotion);

  const rawPromotionYaml = useMemo(() => stringify(promotion), [promotion]);

  return (
    <Drawer
      open={props.visible}
      onClose={props.hide}
      size='1400px'
      title={<PromotionTitle promotion={promotion} freight={freight} />}
      extra={
        promotion && (
          <Flex gap={8}>
            {affiliatedStage && (
              <Button
                icon={<FontAwesomeIcon icon={faRefresh} />}
                onClick={() =>
                  refreshStageMutation.mutate({
                    project: promotion.metadata?.namespace || '',
                    stage: affiliatedStage
                  })
                }
                loading={refreshStageMutation.isPending}
              >
                Refresh Stage
              </Button>
            )}
            <Button icon={<FontAwesomeIcon icon={faFileCode} />} onClick={() => setYamlOpen(true)}>
              YAML
            </Button>
          </Flex>
        )
      }
    >
      {getPromotionQuery.isLoading && <LoadingState />}
      {!getPromotionQuery.isLoading && promotion && (
        <Content promotion={promotion} freight={freight} />
      )}
      {!getPromotionQuery.isLoading &&
        !getPromotionQuery.data?.data &&
        (getPromotionQuery.isError ? (
          <Alert type='error' title='Failed to load promotion' />
        ) : (
          <Empty description='Promotion not found' />
        ))}
      <Modal
        open={yamlOpen}
        onCancel={() => setYamlOpen(false)}
        footer={null}
        width='min(1000px, 90vw)'
        title={`Promotion ${props.promotionId}`}
      >
        <YamlEditor value={rawPromotionYaml} height='60vh' disabled />
      </Modal>
    </Drawer>
  );
};
