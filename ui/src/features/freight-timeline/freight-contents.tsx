import { faDocker, faGitAlt } from '@fortawesome/free-brands-svg-icons';
import { faAnchor } from '@fortawesome/free-solid-svg-icons';
import classNames from 'classnames';

import { Freight } from '@ui/gen/api/v2/models';
import { urlForImage } from '@ui/utils/url';

import { CommitInfo } from '../common/commit-info';

import { FreightContentItem } from './freight-content-item';
import { getImageBuiltDate, getImageSource } from './open-container-initiative-utils';

export const FreightContents = (props: {
  freight?: Freight;
  highlighted: boolean;
  horizontal?: boolean;
  dark?: boolean;
  // don't truncate any content
  fullContentVisibility?: boolean;
}) => {
  const { freight, highlighted, horizontal, dark } = props;
  // Not highlighted is a step quieter than highlighted, but still reads on the
  // chip it sits on (gray-200 / neutral-700): the old gray-400 and neutral-500
  // were under 2:1 there. Highlighted and hovered take the theme's link color.
  const linkClass = `${highlighted ? 'text-[color:var(--kargo-color-link)]' : 'text-gray-600 dark:text-neutral-300'} hover:text-[color:var(--kargo-color-link-hover)] hover:underline max-w-full min-w-0 flex-shrink`;

  return (
    <div
      className={classNames(
        'flex justify-start items-center font-mono text-xs flex-shrink max-h-full max-w-full flex-wrap',
        {
          'text-gray-700 dark:text-neutral-200 hover:text-gray-800 dark:hover:text-neutral-100':
            highlighted,
          'text-gray-600 dark:text-neutral-300 hover:text-gray-700 dark:hover:text-neutral-200':
            !highlighted,
          'flex-col w-44 overflow-y-auto flex-grow-0 flex-nowrap': !horizontal
        }
      )}
    >
      {(freight?.commits || []).map((c) => (
        <FreightContentItem
          dark={dark}
          horizontal={horizontal}
          linkClass={linkClass}
          highlighted={highlighted}
          key={`${c.subscriptionName || ''}:${c.id}`}
          overlay={<CommitInfo commit={c} />}
          subscriptionName={c.subscriptionName}
          icon={faGitAlt}
          href={`${c.repoURL?.replace('.git', '')}/commit/${c.id}`}
          fullContentVisibility={props.fullContentVisibility}
        >
          {c.tag && c.tag.length > 12
            ? c.tag.substring(0, 12) + '...'
            : c.tag || c.id?.substring(0, 6)}
        </FreightContentItem>
      ))}
      {(freight?.images || []).map((i) => (
        <FreightContentItem
          dark={dark}
          horizontal={horizontal}
          linkClass={linkClass}
          highlighted={highlighted}
          key={`${i.subscriptionName || ''}:${i.repoURL}:${i.tag}`}
          title={`${i.repoURL}:${i.tag}`}
          subscriptionName={i.subscriptionName}
          icon={faDocker}
          href={urlForImage(i.repoURL || '')}
          fullContentVisibility={props.fullContentVisibility}
          artifactSource={getImageSource(i?.annotations || {})}
          artifactBuildDate={getImageBuiltDate(i?.annotations || {})}
        >
          {`${props.horizontal ? i.repoURL + ':' : ''}${i.tag}`}
        </FreightContentItem>
      ))}
      {(freight?.charts || []).map((c) => (
        <FreightContentItem
          dark={dark}
          horizontal={horizontal}
          linkClass={linkClass}
          highlighted={highlighted}
          key={`${c.subscriptionName || ''}:${c.repoURL}:${c.version}`}
          title={`${c.repoURL}${c.name ? `/${c.name}` : ''}:${c.version}`}
          subscriptionName={c.subscriptionName}
          fullContentVisibility={props.fullContentVisibility}
          icon={faAnchor}
        >
          {c.version}
        </FreightContentItem>
      ))}
      {(freight?.artifacts || []).map((g) => (
        <FreightContentItem
          key={(g.subscriptionName || '') + g.artifactType}
          highlighted={highlighted}
          subscriptionName={g.subscriptionName}
          linkClass={linkClass}
          fullContentVisibility={props.fullContentVisibility}
          horizontal={horizontal}
          overlay={
            <>
              Subscription Type: {g.artifactType}
              <br />
              Subscription name: {g.subscriptionName}
            </>
          }
        >
          {g.version}
        </FreightContentItem>
      ))}
    </div>
  );
};
