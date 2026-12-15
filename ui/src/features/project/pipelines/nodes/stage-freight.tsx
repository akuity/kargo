import {
  faChevronLeft,
  faChevronRight,
  faCodeCommit,
  faPause
} from '@fortawesome/free-solid-svg-icons';
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome';
import { Button, Flex, Tag, Tooltip, Typography } from 'antd';
import Link from 'antd/es/typography/Link';
import { useEffect, useMemo, useState } from 'react';

import {
  isArtifactChart,
  isArtifactGeneric,
  isArtifactGitCommit,
  isArtifactImage
} from '@ui/features/assemble-freight/artifact-type-guards';
import { PromotionStatusPhase } from '@ui/features/common/promotion-status/utils';
import { TruncateMiddle } from '@ui/features/common/truncate-middle';
import { getCurrentFreight } from '@ui/features/common/utils';
import {
  getGitCommitURL,
  getImageBuiltDate,
  getImageSource
} from '@ui/features/freight-timeline/open-container-initiative-utils';
import { useGetFreightCreation } from '@ui/features/project/pipelines/freight/use-get-freight-creation';
import { ArtifactReference, Chart, GitCommit, Image, Stage } from '@ui/gen/api/v2/models';

import './stage-node.less';

import { useDictionaryContext } from '../context/dictionary-context';
import { useFreightTimelineControllerContext } from '../context/freight-timeline-controller-context';
import { humanComprehendableArtifact } from '../freight/artifact-parts-utils';
import { shortVersion } from '../freight/short-version-utils';
import { getAutoPromotionHold, holdStateMessage } from '../promotion/auto-promotion';

import {
  ArtifactTypes,
  resolveArtifact,
  resolveWarehouse,
  selectNextArtifact,
  selectPreviousArtifact
} from './artifact-selector-utils';
import { getLastPromotionRef, NODE_TEXT_SUFFIX_LENGTH } from './stage-meta-utils';

export const StageFreight = (props: { stage: Stage }) => {
  const dictionaryContext = useDictionaryContext();
  const freightTimelineControllerContext = useFreightTimelineControllerContext();

  const currentFreight = useMemo(() => getCurrentFreight(props.stage), [props.stage]);

  const warehouses = currentFreight?.map((f) => f.origin?.name);

  const lastPromotion = getLastPromotionRef(props.stage);
  const lastSucceededOrigin =
    lastPromotion?.phase === PromotionStatusPhase.SUCCEEDED
      ? lastPromotion.freightOrigin
      : undefined;

  const [preferredWarehouse, setPreferredWarehouse] = useState(lastSucceededOrigin);
  const [preferredArtifact, setPreferredArtifact] = useState<ArtifactTypes>();

  useEffect(() => {
    if (!lastSucceededOrigin) {
      return;
    }

    setPreferredWarehouse(lastSucceededOrigin);
    setPreferredArtifact(undefined);
  }, [lastPromotion?.kind, lastPromotion?.name, lastSucceededOrigin]);

  const selectedWarehouse = resolveWarehouse(warehouses, preferredWarehouse);

  const selectedFreight = useMemo(
    () => currentFreight?.find((f) => f?.origin?.name === selectedWarehouse),
    [currentFreight, selectedWarehouse]
  );

  const setSelectedWarehouse = (warehouse?: string) => {
    setPreferredWarehouse(warehouse);
    setPreferredArtifact(undefined);
  };

  const selectedAutoPromotionHold = useMemo(
    () => getAutoPromotionHold(props.stage, selectedFreight?.origin),
    [props.stage, selectedFreight]
  );

  const selectedFreightAlias = useMemo(
    () => dictionaryContext?.freightById?.[selectedFreight?.name || '']?.alias,
    [selectedFreight]
  );
  const showFreightAlias = freightTimelineControllerContext?.preferredFilter?.showAlias;

  const selectedArtifact = resolveArtifact(selectedFreight, preferredArtifact);

  const onNextArtifact = () => {
    if (selectedFreight) {
      setPreferredArtifact(selectNextArtifact(selectedFreight, selectedArtifact as ArtifactTypes));
    }
  };

  const onPreviousArtifact = () => {
    if (selectedFreight) {
      setPreferredArtifact(
        selectPreviousArtifact(selectedFreight, selectedArtifact as ArtifactTypes)
      );
    }
  };

  const onNextWarehouse = () => {
    const currentWarehouseIndex = warehouses.findIndex((w) => w === selectedWarehouse);

    const nextWarehouseIndex = (currentWarehouseIndex + 1) % warehouses?.length;

    setSelectedWarehouse(warehouses[nextWarehouseIndex]);
  };

  const onPreviousWarehouse = () => {
    const currentWarehouseIndex = warehouses.findIndex((w) => w === selectedWarehouse);

    let nextWarehouseIndex = currentWarehouseIndex - 1;

    if (nextWarehouseIndex < 0) {
      nextWarehouseIndex = warehouses.length - 1;
    }

    setSelectedWarehouse(warehouses[nextWarehouseIndex]);
  };

  const freightCreation = useGetFreightCreation(
    dictionaryContext?.freightById?.[selectedFreight?.name || '']
  );

  if (!currentFreight?.length) {
    return null;
  }

  const noOfGitCommits = selectedFreight?.commits?.length || 0;
  const noOfHelmReleases = selectedFreight?.charts?.length || 0;
  const noOfContainerImages = selectedFreight?.images?.length || 0;
  const noOfGenericArtifacts = selectedFreight?.artifacts?.length || 0;

  const totalArtifacts =
    noOfContainerImages + noOfGitCommits + noOfHelmReleases + noOfGenericArtifacts;
  const holdIcon = selectedAutoPromotionHold ? (
    <Tooltip title={holdStateMessage(props.stage, selectedFreight?.origin)}>
      <span className='inline-flex text-[10px] text-orange-600'>
        <FontAwesomeIcon icon={faPause} />
      </span>
    </Tooltip>
  ) : null;

  return (
    <>
      {warehouses?.length > 1 && (
        <Flex align='center' justify='center' className='text-[10px] font-light'>
          <Button
            icon={<FontAwesomeIcon icon={faChevronLeft} />}
            size='small'
            type='text'
            className='mr-auto text-[10px]'
            onClick={onPreviousWarehouse}
          />
          <TruncateMiddle
            className='max-w-full'
            suffixLength={NODE_TEXT_SUFFIX_LENGTH}
            title={selectedWarehouse}
          >
            {selectedWarehouse || ''}
          </TruncateMiddle>
          <Button
            icon={<FontAwesomeIcon icon={faChevronRight} />}
            size='small'
            type='text'
            className='ml-auto text-[10px]'
            onClick={onNextWarehouse}
          />
        </Flex>
      )}

      <Flex align='center' justify='center' className='my-2'>
        {totalArtifacts > 1 && (
          <Button
            icon={<FontAwesomeIcon icon={faChevronLeft} />}
            size='small'
            type='text'
            className='mr-auto text-[10px]'
            onClick={onPreviousArtifact}
          />
        )}

        <div className='scale-90 flex flex-col items-center min-w-0 overflow-hidden'>
          {showFreightAlias && (
            <Flex
              align='center'
              justify='center'
              gap={4}
              className='text-[10px] text-center mb-1 max-w-full'
            >
              {holdIcon}
              <TruncateMiddle
                className='max-w-full'
                suffixLength={NODE_TEXT_SUFFIX_LENGTH}
                title={selectedFreightAlias}
              >
                {selectedFreightAlias || ''}
              </TruncateMiddle>
            </Flex>
          )}

          <Flex align='center' justify='center' gap={4}>
            {!showFreightAlias && holdIcon}
            <Artifact artifact={selectedArtifact} />
          </Flex>

          {freightCreation && (
            <Typography.Text
              type='secondary'
              className='text-[8px] mt-1'
              title={freightCreation?.abs?.toString()}
            >
              {freightCreation?.relative}
            </Typography.Text>
          )}
        </div>

        {totalArtifacts > 1 && (
          <Button
            icon={<FontAwesomeIcon icon={faChevronRight} />}
            size='small'
            type='text'
            className='ml-auto text-[10px]'
            onClick={onNextArtifact}
          />
        )}
      </Flex>
    </>
  );
};

const subscriptionTitle = (base: string | undefined, subscriptionName: string | undefined) =>
  subscriptionName ? `${base} (subscription: ${subscriptionName})` : base;

const Artifact = (props: { artifact: string | GitCommit | Chart | Image | ArtifactReference }) => {
  if (typeof props.artifact === 'string') {
    return (
      <Typography.Text type='secondary' className='text-xs'>
        Empty Freight
      </Typography.Text>
    );
  }

  // A generic artifact has no repository to name it, so its subscription name
  // is all the carousel can show alongside the version.
  if (isArtifactGeneric(props.artifact)) {
    return (
      <Tag
        bordered={false}
        color='geekblue'
        title={subscriptionTitle(props.artifact.version, props.artifact.subscriptionName)}
      >
        <Flex justify='center' align='center' wrap>
          <div>{props.artifact.version}</div>

          {!!props.artifact.subscriptionName && (
            <span className='text-[10px] ml-1'>{props.artifact.subscriptionName}</span>
          )}
        </Flex>
      </Tag>
    );
  }

  const source = (
    <span className='text-[10px] ml-1'>{humanComprehendableArtifact(props.artifact)}</span>
  );

  if (isArtifactGitCommit(props.artifact)) {
    const url = getGitCommitURL(props.artifact.repoURL || '', props.artifact.id || '');

    let TagComponent = (
      <Tag
        title={subscriptionTitle(props.artifact.repoURL, props.artifact.subscriptionName)}
        bordered={false}
        color='geekblue'
      >
        <Flex justify='center' align='center' wrap>
          <div>{props.artifact.id?.slice(0, 7)}</div>

          {source}
        </Flex>
      </Tag>
    );

    if (url) {
      TagComponent = (
        <Link href={url} target='_blank' onClick={(e) => e.stopPropagation()}>
          {TagComponent}
        </Link>
      );
    }

    return (
      <Flex vertical gap={2} align='center'>
        {TagComponent}
        <Typography.Text
          className='text-[10px] text-center'
          type='secondary'
          title={`${props.artifact.author}: ${props.artifact.message}`}
        >
          <FontAwesomeIcon icon={faCodeCommit} className='mr-1' />
          {props.artifact.message?.slice(0, 35)}
          {(props.artifact?.message?.length || 0) > 35 ? '...' : ''}
        </Typography.Text>
      </Flex>
    );
  }

  if (isArtifactChart(props.artifact)) {
    return (
      <Tag
        title={subscriptionTitle(
          `${props.artifact.repoURL}:${props.artifact.version}`,
          props.artifact.subscriptionName
        )}
        bordered={false}
        color='geekblue'
      >
        <Flex wrap justify='center'>
          <div>{shortVersion(props.artifact.version)}</div>

          {source}
        </Flex>
      </Tag>
    );
  }

  if (isArtifactImage(props.artifact)) {
    let imageSourceFromOci = '';
    let imageBuiltDate = '';

    if (props.artifact.annotations) {
      imageSourceFromOci = getImageSource(props.artifact.annotations);
      imageBuiltDate = getImageBuiltDate(props.artifact.annotations);
    }

    let TagComponent = (
      <Tag
        title={subscriptionTitle(
          `${props.artifact.repoURL}:${props.artifact.tag}`,
          props.artifact.subscriptionName
        )}
        bordered={false}
        color='geekblue'
      >
        <Flex justify='center' wrap>
          <div className='text-center'>{shortVersion(props.artifact?.tag)}</div>
          {source}
        </Flex>
      </Tag>
    );

    if (imageSourceFromOci) {
      TagComponent = (
        <Link href={imageSourceFromOci} target='_blank' onClick={(e) => e.stopPropagation()}>
          {TagComponent}
        </Link>
      );
    }

    if (imageBuiltDate) {
      TagComponent = (
        <Flex vertical gap={8}>
          {TagComponent}
          <Typography.Text className='text-[10px] text-center' type='secondary'>
            {imageBuiltDate}
          </Typography.Text>
        </Flex>
      );
    }

    return TagComponent;
  }
};
