import { faArrowsRotate } from '@fortawesome/free-solid-svg-icons';
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome';
import {
  Alert,
  Button,
  Collapse,
  Empty,
  Flex,
  Segmented,
  Skeleton,
  Switch,
  Tag,
  Typography
} from 'antd';
import { useMemo, useState } from 'react';

import { YamlDiffEditor } from '@ui/features/common/code-editor/yaml-diff-editor';
import { useGetStageLiveDiff } from '@ui/gen/api/v2/core/core';
import { LiveDiffApplication, LiveDiffResource, Stage } from '@ui/gen/api/v2/models';
import { ApiError } from '@ui/lib/api/custom-fetch';

type StatusFilter = 'differs' | 'all';

const statusColor: Record<string, string> = {
  Synced: 'green',
  Drifted: 'orange',
  Missing: 'red'
};

const resourceKey = (r: LiveDiffResource) =>
  [r.group || 'core', r.version, r.kind, r.namespace || '', r.name].join('/');

const differs = (r: LiveDiffResource) => r.status !== 'Synced';

// Size each diff to its content, within bounds, so short resources don't leave
// large empty editors.
const editorHeight = (...docs: (string | undefined)[]) => {
  const lines = Math.max(...docs.map((d) => (d ?? '').split('\n').length));
  return `${Math.min(Math.max(lines * 15 + 16, 120), 600)}px`;
};

const shortRevision = (rev = '') => (/^[0-9a-f]{40}$/.test(rev) ? rev.slice(0, 7) : rev);

export const StageLiveDiff = ({ stage }: { stage: Stage }) => {
  const project = stage.metadata?.namespace || '';
  const stageName = stage.metadata?.name || '';

  const [filter, setFilter] = useState<StatusFilter>('differs');
  const [sideBySide, setSideBySide] = useState(true);

  const query = useGetStageLiveDiff(project, stageName, {
    query: {
      // Comparing clones repositories and reads the cluster, so don't do it
      // more often than the user asks for.
      staleTime: Infinity,
      refetchOnWindowFocus: false,
      retry: false
    }
  });

  const data = query.data?.data;
  const applications = data?.applications ?? [];
  const total = data?.summary?.total ?? 0;
  const drifted = data?.summary?.drifted ?? 0;
  const missing = data?.summary?.missing ?? 0;
  const differing = drifted + missing;

  if (query.isLoading) {
    return <Skeleton active />;
  }

  if (query.error) {
    const notEnabled = query.error instanceof ApiError && query.error.is(501);
    return (
      <Alert
        type={notEnabled ? 'info' : 'error'}
        showIcon
        title={notEnabled ? 'Live diff is not enabled' : 'Unable to compare with live state'}
        description={
          notEnabled ? (
            <>
              An operator can enable it by setting <code>api.liveDiff.enabled=true</code> in
              Kargo&apos;s Helm chart.
            </>
          ) : (
            String(query.error.message)
          )
        }
      />
    );
  }

  if (!data?.freight) {
    return <Empty description='This Stage has not been promoted to yet.' />;
  }

  return (
    <Flex vertical gap={16}>
      <Flex justify='space-between' align='center' wrap gap={8}>
        <Flex gap={8} align='center' wrap>
          <Typography.Text>
            Freight{' '}
            <Typography.Text code title={data.freight}>
              {data.freight.slice(0, 7)}
            </Typography.Text>{' '}
            vs. live cluster state
          </Typography.Text>
          {total > 0 && (
            <>
              {differing > 0 ? (
                <Tag color='orange'>
                  {differing} of {total} resource{total === 1 ? '' : 's'} differ
                </Tag>
              ) : (
                <Tag color='green'>All {total} resources match</Tag>
              )}
              {drifted > 0 && <Tag color='orange'>{drifted} drifted</Tag>}
              {missing > 0 && <Tag color='red'>{missing} missing</Tag>}
            </>
          )}
        </Flex>
        <Flex gap={12} align='center'>
          <Segmented
            size='small'
            value={filter}
            onChange={(v) => setFilter(v as StatusFilter)}
            options={[
              { label: 'Differences', value: 'differs' },
              { label: 'All resources', value: 'all' }
            ]}
          />
          <Flex gap={4} align='center'>
            <Switch size='small' checked={sideBySide} onChange={setSideBySide} />
            <Typography.Text type='secondary'>Side by side</Typography.Text>
          </Flex>
          <Button
            size='small'
            icon={<FontAwesomeIcon icon={faArrowsRotate} />}
            loading={query.isFetching}
            onClick={() => query.refetch()}
          >
            Refresh
          </Button>
        </Flex>
      </Flex>

      {applications.length === 0 && (
        <Alert
          type='info'
          showIcon
          title='Nothing to compare'
          description='The last Promotion did not update any Argo CD Applications (via the argocd-update step).'
        />
      )}

      {applications.map((app) => (
        <ApplicationLiveDiff
          key={`${app.namespace}/${app.name}`}
          app={app}
          filter={filter}
          sideBySide={sideBySide}
        />
      ))}
    </Flex>
  );
};

const ApplicationLiveDiff = ({
  app,
  filter,
  sideBySide
}: {
  app: LiveDiffApplication;
  filter: StatusFilter;
  sideBySide: boolean;
}) => {
  const all = useMemo(() => app.resources ?? [], [app.resources]);
  const resources = useMemo(() => (filter === 'all' ? all : all.filter(differs)), [all, filter]);
  const differingKeys = useMemo(() => all.filter(differs).map(resourceKey), [all]);

  return (
    <div>
      <Flex gap={8} align='baseline' wrap className='mb-2'>
        <Typography.Title level={5} style={{ margin: 0 }}>
          {app.name}
        </Typography.Title>
        <Typography.Text type='secondary'>Argo CD Application in {app.namespace}</Typography.Text>
      </Flex>
      {app.sources?.map((src) => (
        <div key={`${src.repoURL}/${src.path}`}>
          <Typography.Text type='secondary' className='text-xs'>
            Desired state: {src.repoURL} <code>{src.path}</code> @{' '}
            <code>{shortRevision(src.revision)}</code>
          </Typography.Text>
        </div>
      ))}
      {app.error && <Alert className='my-2' type='warning' showIcon title={app.error} />}
      {resources.length === 0 ? (
        !app.error && (
          <Typography.Text type='success' className='block mt-2'>
            No differences: all {all.length} resources match the promoted state.
          </Typography.Text>
        )
      ) : (
        <Collapse
          className='mt-2'
          size='small'
          defaultActiveKey={differingKeys}
          items={resources.map((r) => ({
            key: resourceKey(r),
            label: (
              <Flex gap={8} align='center'>
                <Tag color={statusColor[r.status ?? ''] || 'default'}>{r.status}</Tag>
                <Typography.Text strong>{r.kind}</Typography.Text>
                <Typography.Text>
                  {r.namespace ? `${r.namespace}/` : ''}
                  {r.name}
                </Typography.Text>
              </Flex>
            ),
            children:
              r.status === 'Missing' ? (
                <>
                  <Typography.Text type='secondary'>
                    This resource does not exist in the cluster. Desired state:
                  </Typography.Text>
                  <YamlDiffEditor
                    original={r.desired ?? ''}
                    modified=''
                    sideBySide={sideBySide}
                    height={editorHeight(r.desired)}
                  />
                </>
              ) : (
                <>
                  <Flex justify='space-between' className='text-xs mb-1'>
                    <Typography.Text type='secondary'>Desired (promoted Freight)</Typography.Text>
                    <Typography.Text type='secondary'>Live (cluster)</Typography.Text>
                  </Flex>
                  <YamlDiffEditor
                    original={r.desired ?? ''}
                    modified={r.live || ''}
                    sideBySide={sideBySide}
                    height={editorHeight(r.desired, r.live)}
                  />
                </>
              )
          }))}
        />
      )}
    </div>
  );
};
