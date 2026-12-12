import { useGetStageLiveDiff } from '@ui/gen/api/v2/core/core';
import { ApiError } from '@ui/lib/api/custom-fetch';

// useStageLiveDiff compares a Stage's current Freight with the live state of
// the resources it manages. Every caller shares one query, so the Stage's
// Live Diff tab and the Promote drawer never compare twice for one view.
export const useStageLiveDiff = (project: string, stage: string) => {
  const query = useGetStageLiveDiff(project, stage, {
    query: {
      enabled: !!project && !!stage,
      // Comparing clones repositories and reads the cluster, so reuse a recent
      // result rather than comparing on every render or window focus.
      staleTime: 30_000,
      refetchOnWindowFocus: false,
      retry: false,
      // The feature is off by default, and the Promote drawer queries it
      // anyway. Callers explain a 501 themselves (or stay quiet).
      meta: { silent501: true }
    }
  });

  const data = query.data?.data;
  const drifted = data?.summary?.drifted ?? 0;
  const missing = data?.summary?.missing ?? 0;

  return {
    query,
    data,
    applications: data?.applications ?? [],
    total: data?.summary?.total ?? 0,
    drifted,
    missing,
    differing: drifted + missing,
    // The API server answers 501 when an operator has not enabled the feature.
    notEnabled: query.error instanceof ApiError && query.error.is(501)
  };
};
