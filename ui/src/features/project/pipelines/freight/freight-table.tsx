import { IconProp } from '@fortawesome/fontawesome-svg-core';
import { faDocker, faGitAlt } from '@fortawesome/free-brands-svg-icons';
import { faAnchor, faArrowDownShortWide } from '@fortawesome/free-solid-svg-icons';
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome';
import { Table, Tooltip, Typography } from 'antd';
import classNames from 'classnames';
import { useMemo } from 'react';

import { SubscriptionName } from '@ui/features/common/subscription-name';
import { ArtifactMetadata } from '@ui/features/freight/artifact-metadata';
import {
  flattenFreightOrigin,
  TableSource
} from '@ui/features/freight/flatten-freight-origin-utils';
import { Freight } from '@ui/gen/api/v2/models';

import { repoLabel } from '../promotion/freight-comparison-utils';

type FreightTableProps = {
  freight: Freight;
  className?: string;
};

export const FreightTable = (props: FreightTableProps) => {
  const freightSource = useMemo(() => flattenFreightOrigin(props.freight), [props.freight]);
  const showSubscriptionName = useMemo(
    () => freightSource.some((source) => !!source.subscriptionName),
    [freightSource]
  );

  return (
    <>
      {freightSource?.length > 0 && (
        <Table
          className={classNames(props.className)}
          pagination={{ pageSize: 5, hideOnSinglePage: true }}
          tableLayout='fixed'
          dataSource={freightSource}
          columns={[
            {
              title: 'Type',
              width: 90,
              className: 'break-words',
              render: (_, record) => {
                if (record.type === 'other') {
                  return record.artifactType || '-';
                }

                let icon: IconProp = faArrowDownShortWide;

                switch (record.type) {
                  case 'helm':
                    icon = faAnchor;
                    break;
                  case 'image':
                    icon = faDocker;
                    break;
                  case 'git':
                    icon = faGitAlt;
                }

                return <FontAwesomeIcon icon={icon} />;
              }
            },
            {
              title: 'Repo / Name',
              width: '25%',
              render: (_, record) => {
                if (record.type === 'other') {
                  return '-';
                }

                return <span className='break-all'>{repoLabel(record)}</span>;
              }
            },
            ...(showSubscriptionName
              ? [
                  {
                    title: 'Subscription Name',
                    width: '15%',
                    render: (_: unknown, record: TableSource) =>
                      record.subscriptionName ? (
                        <SubscriptionName name={record.subscriptionName} />
                      ) : (
                        '-'
                      )
                  }
                ]
              : []),
            {
              title: 'Version',
              width: '15%',
              className: 'break-all',
              render: (_, record) => {
                switch (record.type) {
                  case 'git':
                    return (
                      <Typography.Text copyable={{ text: record.id }}>
                        <Tooltip title={record.id}>
                          <span className='font-mono'>{record.id.slice(0, 7)}</span>
                        </Tooltip>
                      </Typography.Text>
                    );
                  case 'helm':
                    return record.version;
                  case 'image':
                    return record.tag;
                  default:
                    return record.version || '-';
                }
              }
            },
            {
              // No width: Metadata takes whatever the other columns leave.
              title: 'Metadata',
              render: (_, record) => {
                return <ArtifactMetadata {...record} />;
              }
            }
          ]}
        />
      )}
    </>
  );
};
