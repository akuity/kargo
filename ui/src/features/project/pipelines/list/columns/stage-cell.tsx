import classNames from 'classnames';
import { Fragment } from 'react';
import { generatePath, Link } from 'react-router-dom';

import { paths } from '@ui/config/paths';
import {
  isStageControlFlow,
  useStageAccentColor
} from '@ui/features/project/pipelines/nodes/stage-meta-utils';
import styles from '@ui/features/project/pipelines/nodes/stage-node.module.less';
import { Stage } from '@ui/gen/api/v2/models';

import { getStageSources, maxListedSources } from './stage-sources';

// The Stage as its node heads itself -- its color square and its name -- with
// where it takes its Freight from underneath, which the graph shows as the
// edges into the node and the list has no other way to show.
export const StageCell = ({ stage }: { stage: Stage }) => {
  const accentColor = useStageAccentColor(stage);
  const controlFlow = isStageControlFlow(stage);
  const sources = getStageSources(stage);

  // a control flow Stage keeps the square's place with a gray one, as its
  // node does
  const hasDot = controlFlow || Boolean(accentColor);

  const sourcesTitle = `from ${sources.map((s) => `${s.label} ${s.names.join(', ')}`).join(', ')}`;

  return (
    <div className='min-w-0'>
      <Link
        to={generatePath(paths.stage, {
          name: stage?.metadata?.namespace,
          stageName: stage?.metadata?.name
        })}
        // reads as a name rather than a link, under the pointer too
        className='flex min-w-0 items-center gap-2 text-inherit hover:text-inherit active:text-inherit'
      >
        {hasDot && (
          <span
            className={classNames(styles.dot, controlFlow && styles.dotMuted)}
            style={controlFlow ? undefined : { backgroundColor: accentColor }}
          />
        )}
        <span className='truncate font-semibold'>{stage?.metadata?.name}</span>
        {controlFlow && (
          <span className='flex-none text-xs text-[color:var(--kargo-color-text-tertiary)]'>
            (Control Flow)
          </span>
        )}
      </Link>

      {sources.length > 0 && (
        // lined up under the name, past the square
        <div
          className={classNames(
            'mt-0.5 truncate text-xs text-[color:var(--kargo-color-text-tertiary)]',
            hasDot && 'pl-4'
          )}
          title={sourcesTitle}
        >
          <span aria-hidden className='mr-1'>
            ←
          </span>
          from{' '}
          {sources.map((source, i) => (
            <Fragment key={source.label}>
              {i > 0 && ', '}
              {source.label}{' '}
              <span className='font-medium text-[color:var(--kargo-color-text-secondary)]'>
                {source.names.slice(0, maxListedSources).join(', ')}
              </span>
              {/* the rest are counted, and named in full in the title */}
              {source.names.length > maxListedSources &&
                ` +${source.names.length - maxListedSources}`}
            </Fragment>
          ))}
        </div>
      )}
    </div>
  );
};
