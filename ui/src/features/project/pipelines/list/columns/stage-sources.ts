import { Stage } from '@ui/gen/api/v2/models';

// How many Warehouses, or upstream Stages of a kind, a cell in the list names
// before it folds the rest away.
export const maxListedSources = 3;

export type StageSource = {
  label: 'warehouse' | 'warehouses' | 'stage' | 'stages';
  names: string[];
};

const group = (singular: 'warehouse' | 'stage', names: Set<string>): StageSource[] =>
  names.size ? [{ label: names.size > 1 ? `${singular}s` : singular, names: [...names] }] : [];

// getStageSources says where a Stage takes its Freight from, as the graph
// draws the edges into it: straight from a Warehouse, from the Stages
// upstream of it, or both.
export const getStageSources = (stage: Stage): StageSource[] => {
  const warehouses = new Set<string>();
  const stages = new Set<string>();

  for (const requested of stage.spec?.requestedFreight || []) {
    if (requested.sources?.direct && requested.origin?.name) {
      warehouses.add(requested.origin.name);
    }

    for (const upstream of requested.sources?.stages || []) {
      stages.add(upstream);
    }
  }

  return [...group('warehouse', warehouses), ...group('stage', stages)];
};

// getStageWarehouses names the Warehouses a Stage's Freight originates from,
// however it reaches the Stage, each once.
export const getStageWarehouses = (stage: Stage): string[] => [
  ...new Set(
    (stage.spec?.requestedFreight || [])
      .map((requested) => requested.origin?.name)
      .filter((name): name is string => Boolean(name))
  )
];
