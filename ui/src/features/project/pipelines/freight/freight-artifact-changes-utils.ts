import {
  ArtifactReference,
  Chart,
  Freight,
  FreightReference,
  GitCommit,
  Image
} from '@ui/gen/api/v2/models';

import { FreightArtifactItem, getFreightArtifacts } from './freight-artifact-list-utils';
import { getFreightDiscoveredAt } from './get-freight-discovered-at';

// getPreviousFreight maps each piece of freight, by name, to the one its
// Warehouse discovered just before it. The oldest piece of each Warehouse has
// no entry. Pass every piece of freight, not a filtered list, so that
// filtering the timeline does not change what a card is compared with.
export const getPreviousFreight = (freights: Freight[]): Record<string, Freight> => {
  const oldestFirst = [...freights].sort(
    (a, b) =>
      (getFreightDiscoveredAt(a)?.getTime() || 0) - (getFreightDiscoveredAt(b)?.getTime() || 0)
  );

  const previous: Record<string, Freight> = {};
  const lastByWarehouse = new Map<string, Freight>();

  for (const freight of oldestFirst) {
    const warehouse = freight?.origin?.name || '';
    const before = lastByWarehouse.get(warehouse);

    if (before) {
      previous[freight?.metadata?.name || ''] = before;
    }

    lastByWarehouse.set(warehouse, freight);
  }

  return previous;
};

// Two artifacts are the same one when Kargo would not tell them apart: these
// are the fields it names freight by (pkg/api/freight.go). Each kind of
// artifact has only some of them, and the rest are left empty.
const identity = (artifact: FreightArtifactItem) => {
  const a = artifact as GitCommit & Chart & Image & ArtifactReference;

  return [
    a.artifactType,
    a.subscriptionName,
    a.repoURL,
    a.name,
    a.id,
    a.tag,
    a.digest,
    a.version
  ].join('|');
};

// getChangedArtifacts picks out the artifacts of a piece of freight that
// differ from the previous one's: any artifact it did not carry. Different is
// all it takes -- an older version counts as much as a newer one, and so does
// another tag on the same image or commit, which Kargo makes new freight for
// too. With no previous freight to compare with, every artifact counts as
// changed.
export const getChangedArtifacts = (
  freight?: Freight | FreightReference,
  previous?: Freight | FreightReference
): Set<FreightArtifactItem> => {
  const before = new Set(getFreightArtifacts(previous).map(identity));

  return new Set(
    getFreightArtifacts(freight).filter((artifact) => !before.has(identity(artifact)))
  );
};
