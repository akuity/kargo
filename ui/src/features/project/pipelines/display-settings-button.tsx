import { faGear, faObjectGroup } from '@fortawesome/free-solid-svg-icons';
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome';
import { Button, Popover, Switch } from 'antd';
import classNames from 'classnames';
import { ReactNode, useId, useMemo, useState } from 'react';

import { WarehouseExpanded } from '@ui/extend/types';
import { Stage } from '@ui/gen/api/v2/models';

import { useFreightTimelineControllerContext } from './context/freight-timeline-controller-context';
import { getShowSubscriptionNames } from './freight/subscription-label-utils';
import { getMergeEdges } from './graph/layout-graph';
import { groupNodes } from './group-nodes';

type DisplaySetting =
  | 'showAlias'
  | 'showColors'
  | 'showSubscriptionNames'
  | 'showSubscriptions'
  | 'mergeEdges'
  | 'stepEdges';

const buttonLabel = 'Display settings';

// SettingsSection groups the rows that change one part of the page under its
// name, so settings with like names, such as subscription names on the
// freight timeline and subscriptions in the graph, are told apart. Rows that
// change every part go in a section with no title.
const SettingsSection = (props: { title?: string; children: ReactNode }) => {
  const titleId = useId();

  return (
    // A rule above every section but the first. A titled section is a group
    // named by its title, so a screen reader tells its rows apart too.
    <div
      role={props.title ? 'group' : undefined}
      aria-labelledby={props.title ? titleId : undefined}
      className='flex flex-col gap-2.5 py-2.5 first:pt-0 last:pb-0 border-0 border-t first:border-t-0 border-solid border-gray-200 dark:border-neutral-700'
    >
      {props.title && (
        <div
          id={titleId}
          className='text-[10px] uppercase tracking-wide font-semibold text-gray-500 dark:text-neutral-400'
        >
          {props.title}
        </div>
      )}
      {props.children}
    </div>
  );
};

// SettingSwitch is one row of the dropdown: the setting's name, then its
// switch. The label wraps both, so clicking the name flips the switch too.
const SettingSwitch = (props: {
  label: ReactNode;
  checked: boolean;
  onChange(checked: boolean): void;
  disabled?: boolean;
}) => (
  <label
    className={classNames(
      'flex items-center justify-between gap-6 text-xs',
      props.disabled ? 'cursor-not-allowed' : 'cursor-pointer'
    )}
  >
    {props.label}
    <Switch
      size='small'
      checked={props.checked}
      onChange={props.onChange}
      disabled={props.disabled}
    />
  </label>
);

type DisplaySettingsButtonProps = {
  stages: Stage[];
  warehouses: WarehouseExpanded[];
  pipelineView: 'graph' | 'list';
};

// DisplaySettingsButton holds the preferences that change how the pipeline
// looks rather than which freight or Stages it shows, so they stay apart from
// the filters.
export const DisplaySettingsButton = (props: DisplaySettingsButtonProps) => {
  const ctx = useFreightTimelineControllerContext();
  const [open, setOpen] = useState(false);

  const stackedNodesParents = useMemo(
    () => groupNodes(props.stages, props.warehouses).filter(Boolean),
    [props.stages, props.warehouses]
  );

  if (!ctx) {
    throw new Error('missing context freightTimelineControllerContext');
  }

  const { preferredFilter, setPreferredFilter } = ctx;

  const checked: Record<DisplaySetting, boolean> = {
    showAlias: preferredFilter.showAlias,
    showColors: preferredFilter.showColors,
    showSubscriptionNames: getShowSubscriptionNames(
      preferredFilter.showSubscriptionNames,
      props.warehouses
    ),
    showSubscriptions: preferredFilter.showSubscriptions,
    mergeEdges: getMergeEdges(preferredFilter.mergeEdges, props.stages),
    stepEdges: preferredFilter.stepEdges
  };

  const isGraphView = props.pipelineView === 'graph';

  const settingSwitch = (key: DisplaySetting, label: string, disabled?: boolean) => (
    <SettingSwitch
      label={label}
      checked={checked[key]}
      onChange={(checked) => setPreferredFilter({ ...preferredFilter, [key]: checked })}
      disabled={disabled}
    />
  );

  return (
    <Popover
      trigger='click'
      placement='bottomRight'
      arrow={{ pointAtCenter: true }}
      open={open}
      onOpenChange={setOpen}
      content={
        <div className='flex flex-col'>
          {/* the graph's Stages show freight too, so these change both views */}
          <SettingsSection>
            {settingSwitch('showAlias', 'Alias')}
            {settingSwitch('showColors', 'Colors')}
          </SettingsSection>

          <SettingsSection title='Freight timeline'>
            {settingSwitch('showSubscriptionNames', 'Subscription names')}
          </SettingsSection>

          <SettingsSection title='Graph'>
            {settingSwitch('showSubscriptions', 'Subscriptions', !isGraphView)}
            {settingSwitch('mergeEdges', 'Merge parallel edges', !isGraphView)}
            {settingSwitch('stepEdges', 'Step edges', !isGraphView)}

            <div className='flex items-center justify-between gap-6 text-xs'>
              Group stages
              <Button
                size='small'
                aria-label='Group stages'
                icon={<FontAwesomeIcon icon={faObjectGroup} />}
                onClick={() => {
                  setPreferredFilter({ ...preferredFilter, stackedNodesParents });
                  // Close so the regrouped graph is not hidden behind the dropdown.
                  setOpen(false);
                }}
                disabled={stackedNodesParents.length < 1 || !isGraphView}
              />
            </div>
          </SettingsSection>
        </div>
      }
    >
      <Button
        aria-label={buttonLabel}
        title={buttonLabel}
        icon={<FontAwesomeIcon icon={faGear} />}
      />
    </Popover>
  );
};
