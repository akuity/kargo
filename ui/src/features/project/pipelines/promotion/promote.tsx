import { faTruckArrowRight } from '@fortawesome/free-solid-svg-icons';
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome';
import { Button, Drawer, Flex, Tooltip } from 'antd';
import classNames from 'classnames';
import { useMemo } from 'react';
import { generatePath, useLocation, useNavigate } from 'react-router-dom';

import { paths } from '@ui/config/paths';
import { useExtensionsContext } from '@ui/extensions/extensions-context';
import { ModalComponentProps } from '@ui/features/common/modal/modal-context';
import { getCurrentFreightForComparison } from '@ui/features/common/utils';
import { IAction, useActionContext } from '@ui/features/project/pipelines/context/action-context';
import { StageLiveDiff } from '@ui/features/stage/tabs/live-diff/live-diff';
import { LiveDiffPromotionAlert } from '@ui/features/stage/tabs/live-diff/live-diff-promotion-alert';
import { usePromoteDownstream, usePromoteToStage } from '@ui/gen/api/v2/core/core';
import { Freight, Stage } from '@ui/gen/api/v2/models';

import { useDictionaryContext } from '../context/dictionary-context';
import { isStageControlFlow, isStageTargetAware } from '../nodes/stage-meta-utils';

import { FreightDetails } from './freight-details';
import styles from './promote.module.less';
import { isPromotionWindowClosed, promotionWindowClosedMessage } from './promotion-window';
import { useNavigatePromotion } from './use-navigate-promotion';

const LIVE_DIFF_TAB = 'live-diff';

type PromoteProps = ModalComponentProps & {
  stage: Stage;
  freight: Freight;
};

export const Promote = (props: PromoteProps) => {
  const actionContext = useActionContext();
  const navigate = useNavigate();
  const location = useLocation();
  const navigatePromotion = useNavigatePromotion();
  const { promoteTabs } = useExtensionsContext();

  const dictionaryContext = useDictionaryContext();

  const isDownstreamPromotion =
    actionContext?.action?.type === IAction.PROMOTE_DOWNSTREAM || isStageControlFlow(props.stage);

  const freightAlias = props.freight?.alias;
  const stageName = props.stage?.metadata?.name;
  const projectName = props.stage?.metadata?.namespace;

  const currentFreightOnStage = useMemo(
    () => getCurrentFreightForComparison(props.stage, props.freight),
    [props.stage, props.freight]
  );

  const promoteActionMutation = usePromoteToStage({
    mutation: {
      onSuccess: (response) => {
        // A target-aware Stage promotes through a PromotionRollout, so the
        // response is a PromotionRollout and there is no Promotion to open.
        // Send the user to the Stage's Promotions tab, where the rollout and
        // whatever it reports are listed.
        if (isStageTargetAware(props.stage)) {
          navigate(
            generatePath(paths.stage, {
              name: projectName,
              stageName
            })
          );

          actionContext?.cancel();
          return;
        }

        // navigate
        navigatePromotion(projectName, response.data?.metadata?.name);

        actionContext?.cancel();
      }
    }
  });

  const promoteDownstreamActionMutation = usePromoteDownstream({
    mutation: {
      onSuccess: () => {
        // navigate
        navigate(
          generatePath(paths.project, {
            name: projectName
          })
        );

        actionContext?.cancel();
      }
    }
  });

  const onPromote = () => {
    const payload = {
      stage: stageName || '',
      project: projectName || '',
      data: { freight: props.freight?.metadata?.name }
    };

    if (isDownstreamPromotion) {
      promoteDownstreamActionMutation.mutate(payload);
      return;
    }

    promoteActionMutation.mutate(payload);
  };

  // Opens the drawer's Live Diff tab, which TabsWithUrl reads from the URL.
  const openLiveDiff = () => {
    const params = new URLSearchParams(location.search);
    params.set('tab', LIVE_DIFF_TAB);
    navigate({ search: params.toString() });
  };

  // a closed promotion window forbids promotion of this Stage. Downstream
  // promotions target other Stages, each gated by its own window.
  const windowClosed = !isDownstreamPromotion && isPromotionWindowClosed(props.stage);

  // Live Diff compares with the Stage's last Promotion, which neither a
  // downstream promotion nor a target-aware Stage has.
  const showLiveDiff = !isDownstreamPromotion && !isStageTargetAware(props.stage);

  let promotingTo = stageName || '';

  if (isDownstreamPromotion) {
    promotingTo = [...(dictionaryContext?.subscribersByStage?.[promotingTo] || [])].join(', ');
  }

  return (
    <Drawer
      open={props.visible}
      onClose={props.hide}
      title={
        <Flex align='center'>
          Promote {freightAlias} to {promotingTo}
        </Flex>
      }
      size='1400px'
      footer={
        <Tooltip title={windowClosed ? promotionWindowClosedMessage(props.stage) : undefined}>
          <Button
            size='large'
            className={classNames(styles['promote-btn'], 'ml-auto mt-5')}
            icon={<FontAwesomeIcon icon={faTruckArrowRight} />}
            onClick={onPromote}
            disabled={windowClosed}
            loading={promoteActionMutation.isPending || promoteDownstreamActionMutation.isPending}
          >
            Promote{isDownstreamPromotion && ' to downstream'}
          </Button>
        </Tooltip>
      }
    >
      <div className='-mt-4'>
        {showLiveDiff && <LiveDiffPromotionAlert stage={props.stage} onViewDiff={openLiveDiff} />}
        <FreightDetails
          freight={props.freight}
          comparison={{ currentFreight: currentFreightOnStage }}
          additionalTabs={[
            ...(!showLiveDiff
              ? []
              : [
                  {
                    key: LIVE_DIFF_TAB,
                    label: 'Live Diff',
                    children: <StageLiveDiff stage={props.stage} />
                  }
                ]),
            ...promoteTabs.map((data, index) => ({
              children: <data.component freight={props.freight} stage={props.stage} />,
              key: String(data.label + index),
              label: data.label,
              icon: data.icon
            }))
          ]}
        />
      </div>
    </Drawer>
  );
};
