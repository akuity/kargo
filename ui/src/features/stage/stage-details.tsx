import {
  faBarsStaggered,
  faBullseye,
  faCircleCheck,
  faCircleExclamation,
  faCircleUp,
  faCodeCompare,
  faGear,
  faHistory,
  faPlay
} from '@fortawesome/free-solid-svg-icons';
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome';
import { Alert, Button, Drawer, Flex, Skeleton, Tabs, Typography } from 'antd';
import moment from 'moment';
import { useEffect, useMemo, useState } from 'react';
import { generatePath, Link, useNavigate, useParams } from 'react-router-dom';
import { stringify } from 'yaml';

import { SHARD_LABEL_KEY } from '@ui/config/labels';
import { paths } from '@ui/config/paths';
import { useExtensionsContext } from '@ui/extensions/extensions-context';
import { Description } from '@ui/features/common/description';
import { HealthStatusIcon } from '@ui/features/common/health-status/health-status-icon';
import { useStageControllerStatus } from '@ui/features/common/stage-status/use-stage-controller-status';
import { getCurrentFreightByWarehouse } from '@ui/features/common/utils';
import {
  getLastPromotionRef,
  isStageTargetAware
} from '@ui/features/project/pipelines/nodes/stage-meta-utils';
import { getAutoPromotionHoldEntries } from '@ui/features/project/pipelines/promotion/auto-promotion';
import { ResumeAutoPromotionDrawer } from '@ui/features/project/pipelines/promotion/resume-auto-promotion-drawer';
import { useGetStage } from '@ui/gen/api/v2/core/core';
import { Stage } from '@ui/gen/api/v2/models';
import { useGetConfig } from '@ui/gen/api/v2/system/system';

import YamlEditor from '../common/code-editor/yaml-editor-lazy';
import { useModal } from '../common/modal/use-modal';
import { StageConditionIcon } from '../common/stage-status/stage-condition-icon';

import { Promotions } from './promotions';
import { RequestedFreight } from './requested-freight';
import { StageActions } from './stage-actions';
import { FreightHistory } from './tabs/freight-history/freight-history';
import { useGetFreightMap } from './tabs/freight-history/use-get-freight-map';
import { StageLiveDiff } from './tabs/live-diff/live-diff';
import { StageSettings } from './tabs/settings/stage-settings';
import { StageTargets } from './tabs/targets/targets';
import { useCurrentRound } from './use-current-round';
import { useImages } from './use-images';
import { roundBlock } from './utils/round';
import { Verifications } from './verifications';

enum TabsTypes {
  TARGETS = 'Targets',
  PROMOTION = 'Promotion',
  VERIFICATIONS = 'Verification',
  LIVE_DIFF = 'Live Diff',
  LIVE_MANIFEST = 'Live Manifest',
  FREIGHT_HISTORY = 'Freight History',
  SETTINGS = 'Settings'
}

export const StageDetails = ({ stage }: { stage: Stage }) => {
  const { name: projectName, stageName, promotionRolloutNumber } = useParams();
  // The round the route names, if it names one: a PromotionRollout by number.
  const openRound = promotionRolloutNumber;
  const navigate = useNavigate();

  const images = useImages([stage]);

  const freightMap = useGetFreightMap(projectName || '');
  const currentFreight = useMemo(
    () => getCurrentFreightByWarehouse(stage, freightMap),
    [stage, freightMap]
  );

  const onClose = () => navigate(generatePath(paths.project, { name: projectName }));
  const [isVerificationRunning, setIsVerificationRunning] = useState(false);

  const verifications = useMemo(() => {
    setIsVerificationRunning(false);
    return (stage.status?.freightHistory || [])
      .flatMap(
        (freight) =>
          freight.verificationHistory?.map((verification) => {
            if (verification.phase === 'Running' || verification.phase === 'Pending') {
              setIsVerificationRunning(true);
            }
            return {
              ...verification,
              freight
            };
          }) || []
      )
      .sort((a, b) => moment(b?.startTime).diff(moment(a?.startTime)));
  }, [stage]);

  const stageQuery = useGetStage(projectName || '', stage?.metadata?.name || '');

  // The tab a user picks sticks; until then a target-aware Stage opens on its
  // Targets tab and a classic Stage on Promotions. A link to one round of
  // promotion opens on Promotions whatever the Stage is, since that is the tab
  // the round is read in.
  const [pickedTab, setActiveTab] = useState<TabsTypes>();
  const targetAware = isStageTargetAware(stage);
  const defaultTab = targetAware && !openRound ? TabsTypes.TARGETS : TabsTypes.PROMOTION;
  const activeTab = pickedTab ?? defaultTab;

  // Opening a round counts as picking the Promotions tab, so stepping back out
  // of the round lands on the list it was opened from. Without this, a reader
  // who arrived by link rather than by clicking the tab has picked nothing, and
  // leaving the round would drop a target-aware Stage back to its Targets tab --
  // somewhere they have never been.
  useEffect(() => {
    if (openRound) {
      setActiveTab(TabsTypes.PROMOTION);
    }
  }, [openRound]);

  // When a target-aware Stage's latest round cannot progress, say so once,
  // above the tabs, so the Targets and Promotions tabs both sit under the
  // explanation rather than each hinting at it.
  const round = useCurrentRound(projectName || '', stage);
  const block = roundBlock(round);

  useEffect(() => {
    if (activeTab === TabsTypes.LIVE_MANIFEST) {
      stageQuery.refetch();
    }
  }, [stage, activeTab]);

  const rawStageYaml = useMemo(() => stringify(stageQuery.data?.data), [stageQuery.data?.data]);

  const getConfigQuery = useGetConfig();
  const config = getConfigQuery.data?.data;

  const shardKey = stage?.metadata?.labels?.[SHARD_LABEL_KEY] || '';
  const argocdShard = config?.argocdShards?.[shardKey];

  const { stageTabs } = useExtensionsContext();

  const { controllerName, isControllerDead } = useStageControllerStatus(stage);

  return (
    <Drawer
      open={!!stageName}
      onClose={onClose}
      size='80%'
      title={
        <Flex justify='space-between' className='font-normal'>
          <div>
            <Flex gap={16} align='center'>
              <Typography.Title level={2} style={{ margin: 0 }}>
                {stage.metadata?.name}
              </Typography.Title>
              <Flex gap={4}>
                <StageConditionIcon
                  stage={stage}
                  isControllerDead={isControllerDead}
                  controllerName={controllerName}
                />

                {!!stage.status?.health && <HealthStatusIcon health={stage.status?.health} />}
              </Flex>
            </Flex>
            <div className='-mt-1'>
              <Typography.Text type='secondary'>{projectName}</Typography.Text>
              <Description item={stage} loading={false} className='mt-2' />
            </div>
          </div>
          <StageActions
            stage={stage}
            verificationRunning={isVerificationRunning}
            argocdShard={argocdShard}
          />
        </Flex>
      }
    >
      {stage && (
        <div className='flex flex-col h-full'>
          <div className='flex flex-col gap-8 flex-1 pb-10'>
            <RequestedFreight
              requestedFreight={stage?.spec?.requestedFreight || []}
              projectName={projectName}
              itemStyle={{ minWidth: '250px', maxWidth: '480px' }}
              className='space-y-5'
              currentFreight={currentFreight}
            />
            <AutoPromotionHolds stage={stage} />
            {block && (
              <Alert
                type='warning'
                showIcon
                icon={<FontAwesomeIcon icon={faCircleExclamation} />}
                title={block.title}
                description={block.description}
              />
            )}
            <Tabs
              className='flex-1'
              defaultActiveKey='1'
              style={{ minHeight: 'fit-content' }}
              activeKey={activeTab}
              onChange={(newActiveTab) => {
                setActiveTab(newActiveTab as TabsTypes);
                // Leaving the Promotions tab leaves the round that was open in
                // it, so the URL stops naming one it is no longer showing.
                if (openRound && newActiveTab !== TabsTypes.PROMOTION) {
                  navigate(generatePath(paths.stage, { name: projectName, stageName }));
                }
              }}
              items={[
                ...(targetAware
                  ? [
                      {
                        key: TabsTypes.TARGETS,
                        label: 'Targets',
                        icon: <FontAwesomeIcon icon={faBullseye} />,
                        children: (
                          <StageTargets
                            projectName={projectName || ''}
                            stage={stage}
                            round={round}
                          />
                        )
                      }
                    ]
                  : []),
                {
                  key: TabsTypes.PROMOTION,
                  label: 'Promotions',
                  icon: <FontAwesomeIcon icon={faCircleUp} />,
                  children: <Promotions stage={stage} argocdShard={argocdShard} />
                },
                {
                  key: TabsTypes.VERIFICATIONS,
                  label: 'Verifications',
                  icon: <FontAwesomeIcon icon={faCircleCheck} />,
                  children: (
                    <Verifications
                      verifications={verifications}
                      images={Array.from(images.keys())}
                    />
                  )
                },
                // Live Diff compares with the Stage's last Promotion, which a
                // target-aware Stage does not record.
                ...(targetAware
                  ? []
                  : [
                      {
                        key: TabsTypes.LIVE_DIFF,
                        label: 'Live Diff',
                        icon: <FontAwesomeIcon icon={faCodeCompare} />,
                        children: <StageLiveDiff stage={stage} />
                      }
                    ]),
                {
                  key: TabsTypes.LIVE_MANIFEST,
                  label: 'Live Manifest',
                  icon: <FontAwesomeIcon icon={faBarsStaggered} />,
                  className: 'h-full pb-2',
                  children: stageQuery.isLoading ? (
                    <Skeleton />
                  ) : (
                    <YamlEditor value={rawStageYaml} height='700px' disabled />
                  )
                },
                {
                  key: TabsTypes.FREIGHT_HISTORY,
                  label: 'Freight History',
                  icon: <FontAwesomeIcon icon={faHistory} />,
                  children: (
                    <FreightHistory
                      requestedFreights={stage?.spec?.requestedFreight || []}
                      freightHistory={stage?.status?.freightHistory}
                      currentActiveFreight={getLastPromotionRef(stage)?.freightName}
                      projectName={projectName || ''}
                      stageName={stageName || ''}
                    />
                  )
                },
                ...stageTabs.map((data, index) => ({
                  children: <data.component stage={stage} />,
                  key: String(data.label + index),
                  label: data.label,
                  icon: data.icon
                })),
                {
                  key: TabsTypes.SETTINGS,
                  label: 'Settings',
                  icon: <FontAwesomeIcon icon={faGear} />,
                  children: <StageSettings />
                }
              ]}
            />
          </div>
        </div>
      )}
    </Drawer>
  );
};

const AutoPromotionHolds = ({ stage }: { stage: Stage }) => {
  const holds = getAutoPromotionHoldEntries(stage);
  const { show } = useModal();

  if (holds.length === 0) {
    return null;
  }
  return (
    <Alert
      type='warning'
      title='Auto-promotion paused'
      description={
        <div className='flex flex-col gap-1'>
          {holds.map(({ key, hold }) => (
            <Typography.Text key={key} type='secondary' className='text-sm'>
              {key}
              {hold.freightName && `: ${hold.freightName}`}
              {hold.promotionName && (
                <>
                  {' via '}
                  <Link
                    to={generatePath(paths.promotion, {
                      name: stage.metadata?.namespace || '',
                      promotionId: hold.promotionName
                    })}
                  >
                    {hold.promotionName}
                  </Link>
                </>
              )}
              {hold.actor && ` by ${hold.actor}`}
              {hold.createdAt && ` at ${moment(hold.createdAt).format('YYYY-MM-DD HH:mm')}`}
            </Typography.Text>
          ))}
        </div>
      }
      action={
        <Button
          size='small'
          icon={<FontAwesomeIcon icon={faPlay} />}
          onClick={() =>
            show((p) => (
              <ResumeAutoPromotionDrawer stage={stage} open={p.visible} onClose={p.hide} />
            ))
          }
        >
          Resume
        </Button>
      }
    />
  );
};

export default StageDetails;
