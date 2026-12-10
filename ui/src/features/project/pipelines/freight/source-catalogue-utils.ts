import { isAfter } from 'date-fns';

import { Freight } from '@ui/gen/api/v2/models';

import { getFreightDiscoveredAt } from './get-freight-discovered-at';

export const catalogueFreights = (freights: Freight[]) => {
  const catalogue = {
    images: new Set<string>(),
    commits: new Set<string>(),
    charts: new Set<string>()
  };

  for (const freight of freights) {
    if (freight?.images?.length) {
      for (const image of freight.images) {
        catalogue.images.add(image.repoURL || '');
      }
    }

    if (freight?.commits?.length) {
      for (const commit of freight.commits) {
        catalogue.commits.add(commit.repoURL || '');
      }
    }

    if (freight?.charts?.length) {
      for (const chart of freight.charts) {
        catalogue.charts.add(chart.repoURL || '');
      }
    }
  }

  return catalogue;
};

export const catalogueFreightVersions = (freights: Freight[]) => {
  const catalogue = {
    images: new Set<string>(),
    commits: new Set<string>(),
    charts: new Set<string>()
  };

  for (const freight of freights) {
    if (freight?.images?.length) {
      for (const image of freight.images) {
        catalogue.images.add(image.tag || '');
      }
    }

    if (freight?.commits?.length) {
      for (const commit of freight.commits) {
        catalogue.commits.add(commit.id || '');
      }
    }

    if (freight?.charts?.length) {
      for (const chart of freight.charts) {
        catalogue.charts.add(chart.version || '');
      }
    }
  }

  return catalogue;
};

export const filterFreightByVersion = (versions: string[]) => (_freight: Freight) => {
  const freight = { ..._freight };

  if (!versions.length) {
    return freight;
  }

  freight.images = freight.images?.filter((image) => versions.includes(image.tag || ''));
  freight.commits = freight.commits?.filter((commit) => versions.includes(commit.tag || ''));
  freight.charts = freight.charts?.filter((chart) => versions.includes(chart.version || ''));

  if (!freight.images?.length && !freight.charts?.length && !freight.commits?.length) {
    return null;
  }

  return freight;
};

export const filterFreightBySource = (repoURLs: string[]) => (_freight: Freight) => {
  // Kept as it is when there is nothing to filter: the same object from one
  // update to the next, so a memoized card is not re-rendered for it.
  if (repoURLs.includes('') || !repoURLs.length) {
    return _freight;
  }

  // clone is must
  const freight = { ..._freight };

  freight.images = freight.images?.filter((image) => repoURLs.includes(image.repoURL || ''));

  freight.commits = freight.commits?.filter((commit) => repoURLs.includes(commit.repoURL || ''));

  freight.charts = freight.charts?.filter((chart) => repoURLs.includes(chart.repoURL || ''));

  if (!freight.images?.length && !freight.charts?.length && !freight.commits?.length) {
    return null;
  }

  return freight;
};

export const filterFreightByAlias = (alias: string[]) => (freight: Freight) =>
  alias?.includes(freight?.alias || '');

export const filterFreightByTimerange = (till: Date) => (freight: Freight) => {
  const discoveredAt = getFreightDiscoveredAt(freight);

  if (!discoveredAt) {
    return false;
  }

  return isAfter(discoveredAt, till);
};
