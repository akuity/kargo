import { useMemo, useState } from 'react';

import { ActionContextType, IAction } from './context/action-context';

// The same object until the action changes, so that what reads the action
// context, such as the memoized freight cards, is not re-rendered for a new one.
export const useAction = (): ActionContextType => {
  const [action, setAction] = useState<ActionContextType['action']>();

  return useMemo(
    () => ({
      action,
      actPromote(type, stage) {
        setAction({
          type,
          stage
        });
      },
      actManuallyApprove(freight) {
        setAction({
          type: IAction.MANUALLY_APPROVE,
          freight
        });
      },
      cancel: () => setAction(undefined)
    }),
    [action]
  );
};
