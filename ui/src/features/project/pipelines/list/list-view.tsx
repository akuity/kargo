import { Card, ConfigProvider, Empty, Table, ThemeConfig } from 'antd';
import classNames from 'classnames';
import { useMemo } from 'react';

import { darkChromeBg } from '@ui/config/themeConfig';
import { WarehouseExpanded } from '@ui/extend/types';
import { useTheme } from '@ui/features/common/theme/use-theme';
import { IAction, useActionContext } from '@ui/features/project/pipelines/context/action-context';
import { useEventsWatcher } from '@ui/features/project/pipelines/graph/use-events-watcher';
import { Freight, Stage } from '@ui/gen/api/v2/models';

import { useFreightTimelineControllerContext } from '../context/freight-timeline-controller-context';
import { floatingSurfaceBorderColor } from '../floating-surface';

import { actionColumn } from './columns/action-column';
import { healthColumn } from './columns/health-column';
import { lastPromotionColumn } from './columns/last-promotion-column';
import { phaseColumn } from './columns/phase-column';
import { stageColumn } from './columns/stage-column';
import { versionColumn } from './columns/version-column';
import { warehouseColumn } from './columns/warehouse-column';

// Lines as soft as the borders of the toolbar and freight timeline floating
// over the graph; AntD's own read too bright against the canvas. The table
// writes these straight into its styles, so a CSS value is fine here.
const tableBorders = {
  borderColor: floatingSurfaceBorderColor,
  headerSplitColor: floatingSurfaceBorderColor
};

// On dark the table takes the chrome tone of the sidebar and top bar rather
// than a card's, which stands out of the page too far. Light has it already:
// the top bar is white, as a card is. A real color rather than a CSS variable,
// since AntD mixes the table's header and hover fills from it.
const darkBg = { colorBgContainer: darkChromeBg };

// No fill under the hovered row -- a row is not one thing to click, only the
// links and buttons in it are -- so the hovered row keeps the table's own
// color. Not transparent: the action column is pinned over the others as
// they scroll, and would let them show through.
const lightListTheme: ThemeConfig = {
  components: {
    Table: { ...tableBorders, rowHoverBg: 'var(--kargo-color-bg-container, #fff)' }
  }
};

const darkListTheme: ThemeConfig = {
  components: {
    Card: darkBg,
    Table: { ...darkBg, ...tableBorders, rowHoverBg: darkChromeBg }
  }
};

type PipelineListViewProps = {
  stages: Stage[];
  warehouses: WarehouseExpanded[];
  freights: Freight[];
  className?: string;
  project: string;
};

export const PipelineListView = (props: PipelineListViewProps) => {
  const { isDark } = useTheme();
  const actionContext = useActionContext();
  const freightTimelineControllerContext = useFreightTimelineControllerContext();

  useEventsWatcher(
    props.project,
    undefined,
    freightTimelineControllerContext?.preferredFilter?.warehouses || []
  );

  // live from the watch above, so a Warehouse's refresh item follows its
  // discovery. A Map rather than an object: looked up on an object, a
  // Warehouse named after one of its members, such as `constructor`, would
  // find that member rather than nothing.
  const warehouseByName = useMemo(
    () => new Map(props.warehouses.map((warehouse) => [warehouse.metadata?.name || '', warehouse])),
    [props.warehouses]
  );

  const filteredStages = useMemo(() => {
    const filterWarehouses = freightTimelineControllerContext?.preferredFilter?.warehouses || [];
    const search = freightTimelineControllerContext?.stageSearch?.trim().toLowerCase() || '';

    let stages = props.stages;

    if (filterWarehouses.length) {
      stages = stages.filter((stage) =>
        stage.spec?.requestedFreight?.find((f) => filterWarehouses.includes(f?.origin?.name || ''))
      );
    }

    if (search) {
      stages = stages.filter((stage) => stage.metadata?.name?.toLowerCase().includes(search));
    }

    return stages;
  }, [
    freightTimelineControllerContext?.preferredFilter?.warehouses,
    freightTimelineControllerContext?.stageSearch,
    props.stages
  ]);

  const columns = [
    stageColumn(),
    warehouseColumn(warehouseByName),
    phaseColumn(),
    healthColumn(),
    versionColumn(),
    lastPromotionColumn(),
    actionColumn({
      onPromote: (stage) => actionContext?.actPromote(IAction.PROMOTE, stage),
      warehouseByName
    })
  ];

  return (
    <ConfigProvider theme={isDark ? darkListTheme : lightListTheme}>
      <Card
        className={classNames(props.className, 'm-2')}
        size='small'
        style={{ borderColor: floatingSurfaceBorderColor }}
      >
        <Table
          dataSource={filteredStages}
          rowKey={(stage) => `${stage?.metadata?.name}-${stage?.status?.observedGeneration}`}
          size='small'
          // a window too narrow for the columns scrolls the table rather than
          // crushing them; the actions stay pinned to the right
          scroll={{ x: 'max-content' }}
          locale={{
            emptyText: (
              <Empty
                image={Empty.PRESENTED_IMAGE_SIMPLE}
                description={
                  props.stages.length ? 'No Stages match' : 'This project has no Stages yet'
                }
              />
            )
          }}
          columns={columns}
        />
      </Card>
    </ConfigProvider>
  );
};
