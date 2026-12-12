import { Alert, Button, Flex, Spin, Tag, Typography } from 'antd';

import { Stage } from '@ui/gen/api/v2/models';

import { useStageLiveDiff } from './use-stage-live-diff';

type LiveDiffPromotionAlertProps = {
  stage: Stage;
  // Called when the user asks to see the differences in full.
  onViewDiff?: () => void;
};

// LiveDiffPromotionAlert tells someone about to promote whether the Stage
// still matches its current Freight, so that drift (a manual hotfix, a
// resource deleted by hand) is noticed before a promotion replaces it rather
// than after.
//
// It stays out of the way when there is nothing useful to say: the feature is
// not enabled, the Stage was never promoted to, or the Stage promotes no Argo
// CD Applications.
export const LiveDiffPromotionAlert = ({ stage, onViewDiff }: LiveDiffPromotionAlertProps) => {
  const stageName = stage.metadata?.name || '';
  const { query, data, applications, total, drifted, missing, differing, notEnabled } =
    useStageLiveDiff(stage.metadata?.namespace || '', stageName);

  if (query.isLoading) {
    return (
      <Flex gap={8} align='center' className='mb-4'>
        <Spin size='small' />
        <Typography.Text type='secondary'>
          Comparing {stageName} with its current Freight…
        </Typography.Text>
      </Flex>
    );
  }

  if (notEnabled) {
    return null;
  }

  if (query.error) {
    return (
      <Alert
        className='mb-4'
        type='warning'
        showIcon
        title={`Could not compare ${stageName} with its live state`}
        description={String(query.error.message)}
      />
    );
  }

  if (data?.reason) {
    return (
      <Alert
        className='mb-4'
        type='info'
        showIcon
        title={`${stageName} was not compared with its live state`}
        description={data.reason}
      />
    );
  }

  if (!data?.freight || applications.length === 0) {
    return null;
  }

  const appErrors = applications.filter((app) => app.error);

  if (differing === 0 && appErrors.length === 0) {
    return (
      <Alert
        className='mb-4'
        type='success'
        showIcon
        title={`${stageName} matches its current Freight: all ${total} resources are in sync with the cluster.`}
      />
    );
  }

  return (
    <Alert
      className='mb-4'
      type='warning'
      showIcon
      title={
        <Flex gap={8} align='center' wrap>
          <span>
            {differing > 0
              ? `${stageName} has drifted from its current Freight`
              : `${stageName} could not be fully compared with its current Freight`}
          </span>
          {drifted > 0 && <Tag color='orange'>{drifted} drifted</Tag>}
          {missing > 0 && <Tag color='red'>{missing} missing</Tag>}
          {appErrors.length > 0 && (
            <Tag color='default'>
              {appErrors.length} Application{appErrors.length === 1 ? '' : 's'} not compared
            </Tag>
          )}
        </Flex>
      }
      description={
        differing > 0
          ? 'Promoting syncs the Argo CD Applications to the new desired state: changes made ' +
            'in the cluster to fields set in Git will be overwritten and missing resources ' +
            'recreated, while fields that were only added in the cluster may remain. If any of ' +
            'these changes are deliberate (e.g. a hotfix), make them in Git first.'
          : appErrors.map((app) => `${app.name}: ${app.error}`).join('; ')
      }
      action={
        onViewDiff && (
          <Button size='small' onClick={onViewDiff}>
            View differences
          </Button>
        )
      }
    />
  );
};
