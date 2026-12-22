import { describe, expect, test } from 'vitest';

import { Heartbeat, HeartbeatStatus } from '../../../gen/api/v2/models';
import { getControllerHeartbeatsResponse } from '../../../gen/api/v2/system/system';

import {
  ControllerStatus,
  deadControllerReason,
  getControllerStatus,
  selectControllerLiveness
} from './controller-status';

describe('getControllerStatus()', () => {
  const heartbeats: Record<string, Heartbeat> = {
    default: { status: HeartbeatStatus.StatusAlive },
    'us-east': { status: HeartbeatStatus.StatusAlive },
    'eu-west': { status: HeartbeatStatus.StatusDead }
  };

  const testCases: {
    name: string;
    shard?: string;
    heartbeats?: Record<string, Heartbeat>;
    defaultControllerName?: string;
    expected: ControllerStatus;
  }[] = [
    {
      name: 'heartbeats not loaded yet',
      shard: 'eu-west',
      expected: { controllerName: 'eu-west', isControllerDead: false }
    },
    {
      name: 'no shard, live default controller',
      heartbeats,
      defaultControllerName: 'default',
      expected: { controllerName: 'default', isControllerDead: false }
    },
    {
      name: 'no shard, no default controller',
      heartbeats,
      expected: { controllerName: '', isControllerDead: true }
    },
    {
      name: 'shard with a live controller',
      shard: 'us-east',
      heartbeats,
      defaultControllerName: 'default',
      expected: { controllerName: 'us-east', isControllerDead: false }
    },
    {
      name: 'shard with a dead controller',
      shard: 'eu-west',
      heartbeats,
      defaultControllerName: 'default',
      expected: { controllerName: 'eu-west', isControllerDead: true }
    },
    {
      name: 'shard named after an Object.prototype member',
      shard: 'constructor',
      heartbeats: {},
      expected: { controllerName: 'constructor', isControllerDead: true }
    },
    {
      name: 'shard no controller has ever reported',
      shard: 'typo',
      heartbeats,
      defaultControllerName: 'default',
      expected: { controllerName: 'typo', isControllerDead: true }
    }
  ];

  for (const testCase of testCases) {
    test(testCase.name, () => {
      expect(
        getControllerStatus(testCase.shard, testCase.heartbeats, testCase.defaultControllerName)
      ).toEqual(testCase.expected);
    });
  }
});

describe('deadControllerReason()', () => {
  test('names the controller', () => {
    expect(deadControllerReason('eu-west')).toBe("Controller 'eu-west' is dead or nonexistent");
  });

  test('falls back to the default controller', () => {
    expect(deadControllerReason('')).toBe('The default controller is dead or nonexistent');
  });
});

describe('selectControllerLiveness()', () => {
  const response = (timestamp: string) =>
    ({
      status: 200,
      headers: new Headers(),
      data: {
        defaultController: 'default',
        heartbeats: {
          default: { controller: 'default', status: HeartbeatStatus.StatusAlive, timestamp },
          'eu-west': { controller: 'eu-west', status: HeartbeatStatus.StatusDead, timestamp }
        }
      }
    }) as getControllerHeartbeatsResponse;

  test('keeps only what liveness depends on', () => {
    expect(selectControllerLiveness(response('2026-12-17T10:00:00Z'))).toEqual({
      defaultController: 'default',
      heartbeats: {
        default: { controller: 'default', status: HeartbeatStatus.StatusAlive },
        'eu-west': { controller: 'eu-west', status: HeartbeatStatus.StatusDead }
      }
    });
  });

  test('a renewal alone selects the same liveness', () => {
    expect(selectControllerLiveness(response('2026-12-17T10:00:40Z'))).toEqual(
      selectControllerLiveness(response('2026-12-17T10:00:00Z'))
    );
  });

  test('no heartbeats', () => {
    expect(
      selectControllerLiveness({
        status: 200,
        headers: new Headers(),
        data: {}
      } as getControllerHeartbeatsResponse)
    ).toEqual({ defaultController: undefined, heartbeats: {} });
  });
});
