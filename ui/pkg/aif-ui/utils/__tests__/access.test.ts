import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { isAdminUser } from '@shell/store/type-map';
import {
  canAccessExtension, invalidateAccessCache, ManagementNotReadyError, MANAGEMENT_READY_TIMEOUT_MS, hasAifVerb,
  currentUserId, resetCurrentUserIdCache,
} from '../access';
import type { RancherStore } from '../../types/rancher-types';

vi.mock('@shell/store/type-map', () => ({ isAdminUser: vi.fn() }));

type State = { managementReady: boolean };
type Watcher = { getter: (state: State) => boolean; cb: (value: boolean, oldValue: boolean) => void; active: boolean };

// Minimal store: watch() re-evaluates its getter whenever setReady() changes state.
function createStore(managementReady: boolean) {
  const watchers: Watcher[] = [];
  const state: State = { managementReady };
  const store = {
    state,
    getters:  { 'management/schemaFor': vi.fn(() => null) },
    dispatch: vi.fn(),
    watch:    vi.fn((getter: Watcher['getter'], cb: Watcher['cb']) => {
      const w: Watcher = { getter, cb, active: true };

      watchers.push(w);

      return () => {
        w.active = false;
      };
    }),
  };
  const setReady = (ready: boolean) => {
    const old = state.managementReady;

    state.managementReady = ready;
    watchers.filter((w) => w.active).forEach((w) => w.cb(w.getter(state), old));
  };

  return { store: store as unknown as RancherStore, setReady, watchers };
}

describe('canAccessExtension', () => {
  beforeEach(() => {
    invalidateAccessCache();
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('checks access straight away when the management store is ready', async () => {
    const { store } = createStore(true);

    vi.mocked(isAdminUser).mockReset().mockReturnValue(true);

    await expect(canAccessExtension(store)).resolves.toBe(true);
    expect(store.watch).not.toHaveBeenCalled();
  });

  it('waits for the management store before calling isAdminUser', async () => {
    const { store, setReady, watchers } = createStore(false);

    // Like the real getter: throws "Schemas aren't loaded yet" until the store is ready
    vi.mocked(isAdminUser).mockReset().mockImplementation(() => {
      if (!store.state.managementReady) throw new Error("Schemas aren't loaded yet");

      return true;
    });

    const result = canAccessExtension(store);

    await vi.advanceTimersByTimeAsync(1000);
    expect(isAdminUser).not.toHaveBeenCalled();

    setReady(true);

    await expect(result).resolves.toBe(true);
    expect(watchers[0].active).toBe(false);
  });

  it('keeps waiting while managementReady stays false', async () => {
    const { store, setReady } = createStore(false);

    vi.mocked(isAdminUser).mockReset().mockReturnValue(true);

    const result = canAccessExtension(store);

    setReady(false);
    await vi.advanceTimersByTimeAsync(1000);
    expect(isAdminUser).not.toHaveBeenCalled();

    setReady(true);

    await expect(result).resolves.toBe(true);
  });

  it('fails closed without caching when the management store never loads', async () => {
    const { store, setReady, watchers } = createStore(false);

    vi.mocked(isAdminUser).mockReset().mockReturnValue(true);

    const result = canAccessExtension(store);
    const settled = expect(result).rejects.toBeInstanceOf(ManagementNotReadyError);

    await vi.advanceTimersByTimeAsync(MANAGEMENT_READY_TIMEOUT_MS);

    await settled;
    expect(isAdminUser).not.toHaveBeenCalled();
    expect(watchers[0].active).toBe(false);

    // Not cached: once the store loads, the next navigation is allowed
    setReady(true);
    await expect(canAccessExtension(store)).resolves.toBe(true);
  });

  it('shares one wait between concurrent calls', async () => {
    const { store, setReady } = createStore(false);

    vi.mocked(isAdminUser).mockReset().mockReturnValue(true);

    const results = [canAccessExtension(store), canAccessExtension(store), canAccessExtension(store)];

    expect(store.watch).toHaveBeenCalledTimes(1);
    expect(vi.getTimerCount()).toBe(1);

    setReady(true);

    await expect(Promise.all(results)).resolves.toEqual([true, true, true]);
    expect(isAdminUser).toHaveBeenCalledTimes(1);
  });

  it('shares one in-flight check between concurrent calls', async () => {
    const { store } = createStore(true);

    vi.mocked(isAdminUser).mockReset().mockReturnValue(false);
    (store.getters as Record<string, unknown>)['management/schemaFor'] = vi.fn(() => ({ collectionMethods: ['GET'] }));

    const results = [canAccessExtension(store), canAccessExtension(store)];

    await expect(Promise.all(results)).resolves.toEqual([true, true]);
  });

  it('starts a new check after a timed-out one', async () => {
    const { store, watchers } = createStore(false);

    vi.mocked(isAdminUser).mockReset().mockReturnValue(true);

    const first = canAccessExtension(store);
    const settled = expect(first).rejects.toBeInstanceOf(ManagementNotReadyError);

    await vi.advanceTimersByTimeAsync(MANAGEMENT_READY_TIMEOUT_MS);
    await settled;

    void canAccessExtension(store).catch(() => {});
    expect(store.watch).toHaveBeenCalledTimes(2);
    expect(watchers[1].active).toBe(true);
    await vi.advanceTimersByTimeAsync(MANAGEMENT_READY_TIMEOUT_MS);
  });
});

describe('resolveAccess (via canAccessExtension)', () => {
  beforeEach(() => {
    invalidateAccessCache();
  });

  it('grants access to a non-admin user with a GET grant on aiworkloads, no cluster-owner CRTB', async () => {
    const { store } = createStore(true);

    vi.mocked(isAdminUser).mockReset().mockReturnValue(false);
    (store.getters as Record<string, unknown>)['management/schemaFor'] = vi.fn((type: string) =>
      (type === 'ai-factory.suse.com.aiworkload' ? { collectionMethods: ['GET'] } : null));

    await expect(canAccessExtension(store)).resolves.toBe(true);
  });

  it('denies a user with no schema access to any AIF resource', async () => {
    const { store } = createStore(true);

    vi.mocked(isAdminUser).mockReset().mockReturnValue(false);
    (store.getters as Record<string, unknown>)['management/schemaFor'] = vi.fn(() => null);

    await expect(canAccessExtension(store)).resolves.toBe(false);
  });
});

describe('hasAifVerb', () => {
  it('returns true for an admin user regardless of schema', () => {
    const { store } = createStore(true);

    vi.mocked(isAdminUser).mockReset().mockReturnValue(true);
    (store.getters as Record<string, unknown>)['management/schemaFor'] = vi.fn(() => null);

    expect(hasAifVerb(store, 'aiworkloads', 'POST')).toBe(true);
  });

  it('returns true when collectionMethods includes the HTTP method', () => {
    const { store } = createStore(true);

    vi.mocked(isAdminUser).mockReset().mockReturnValue(false);
    (store.getters as Record<string, unknown>)['management/schemaFor'] = vi.fn(() => ({ collectionMethods: ['GET', 'POST'] }));

    expect(hasAifVerb(store, 'aiworkloads', 'POST')).toBe(true);
  });

  it('returns false when the method is absent from collectionMethods', () => {
    const { store } = createStore(true);

    vi.mocked(isAdminUser).mockReset().mockReturnValue(false);
    (store.getters as Record<string, unknown>)['management/schemaFor'] = vi.fn(() => ({ collectionMethods: ['GET'] }));

    expect(hasAifVerb(store, 'aiworkloads', 'POST')).toBe(false);
  });

  it('checks resourceMethods, not collectionMethods, when scope is "resource"', () => {
    const { store } = createStore(true);

    vi.mocked(isAdminUser).mockReset().mockReturnValue(false);
    (store.getters as Record<string, unknown>)['management/schemaFor'] = vi.fn(() => ({
      collectionMethods: ['GET'], resourceMethods: ['GET', 'PUT']
    }));

    expect(hasAifVerb(store, 'settings', 'PUT', 'resource')).toBe(true);
  });

  it('returns false when no schema exists for the type', () => {
    const { store } = createStore(true);

    vi.mocked(isAdminUser).mockReset().mockReturnValue(false);
    (store.getters as Record<string, unknown>)['management/schemaFor'] = vi.fn(() => null);

    expect(hasAifVerb(store, 'blueprints', 'GET')).toBe(false);
  });

  it('fails closed when the schema lookup throws', () => {
    const { store } = createStore(true);

    vi.mocked(isAdminUser).mockReset().mockReturnValue(false);
    (store.getters as Record<string, unknown>)['management/schemaFor'] = vi.fn(() => {
      throw new Error("Schemas aren't loaded yet");
    });

    expect(hasAifVerb(store, 'settings', 'GET')).toBe(false);
  });

  it('looks up the schema by its singular lowercase kind, not the plural resource name', () => {
    const { store } = createStore(true);
    const schemaFor = vi.fn(() => ({ collectionMethods: ['GET', 'POST'] }));

    vi.mocked(isAdminUser).mockReset().mockReturnValue(false);
    (store.getters as Record<string, unknown>)['management/schemaFor'] = schemaFor;

    hasAifVerb(store, 'aiworkloads', 'POST');
    expect(schemaFor).toHaveBeenCalledWith('ai-factory.suse.com.aiworkload', false, false);

    hasAifVerb(store, 'blueprints', 'GET');
    expect(schemaFor).toHaveBeenCalledWith('ai-factory.suse.com.blueprint', false, false);

    hasAifVerb(store, 'blueprintcatalogs', 'GET');
    expect(schemaFor).toHaveBeenCalledWith('ai-factory.suse.com.blueprintcatalog', false, false);

    hasAifVerb(store, 'settings', 'GET');
    expect(schemaFor).toHaveBeenCalledWith('ai-factory.suse.com.settings', false, false);
  });

  it('fails closed when isAdminUser itself throws (schemas not loaded yet)', () => {
    const { store } = createStore(true);

    vi.mocked(isAdminUser).mockReset().mockImplementation(() => {
      throw new Error("Schemas aren't loaded yet");
    });

    expect(hasAifVerb(store, 'settings', 'GET')).toBe(false);
  });
});


// The operator records the Rancher user ID that created a Blueprint version;
// the UI needs the same ID (the login principal differs for external auth).
describe('currentUserId', () => {
  beforeEach(() => resetCurrentUserIdCache());

  it('returns the ID from Rancher\'s "me" user', async () => {
    const dispatch = vi.fn().mockResolvedValue({ data: [{ id: 'u-abc', username: 'alice' }] });

    await expect(currentUserId({ dispatch } as any)).resolves.toBe('u-abc');
    expect(dispatch).toHaveBeenCalledWith('rancher/request', expect.objectContaining({ url: '/v3/users?me=true' }));
  });

  it('returns null when the request fails', async () => {
    const dispatch = vi.fn().mockRejectedValue(new Error('boom'));

    await expect(currentUserId({ dispatch } as any)).resolves.toBeNull();
  });

  it('asks Rancher only once', async () => {
    const dispatch = vi.fn().mockResolvedValue({ data: [{ id: 'u-abc' }] });

    await currentUserId({ dispatch } as any);
    await currentUserId({ dispatch } as any);

    expect(dispatch).toHaveBeenCalledTimes(1);
  });
});
