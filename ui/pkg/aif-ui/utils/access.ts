import { isAdminUser } from '@shell/store/type-map';
import type { Dispatchable, RancherStore } from '../types/rancher-types';

export const LOCAL_CLUSTER = 'local';
export const CRTB_TYPE    = 'management.cattle.io.clusterroletemplatebinding';
export const AIF_API_GROUP = 'ai-factory.suse.com';

// Steve schema IDs are '<group>.<kind, lowercased>' — the CRD's Kind,
// singular, not the plural resource/route name (confirmed against this
// file's own CRTB_TYPE constant, 'clusterroletemplatebinding', and the AIF
// CRD Kinds themselves: AIWorkload, Blueprint, BlueprintCatalog, Settings).
const AIF_SCHEMA_ID: Record<'aiworkloads' | 'blueprints' | 'blueprintcatalogs' | 'settings', string> = {
  aiworkloads:       `${ AIF_API_GROUP }.aiworkload`,
  blueprints:        `${ AIF_API_GROUP }.blueprint`,
  blueprintcatalogs: `${ AIF_API_GROUP }.blueprintcatalog`,
  settings:          `${ AIF_API_GROUP }.settings`,
};

/**
 * Checks whether the current user can perform an HTTP method against an AIF
 * resource type, using the same schema-existence mechanism Rancher's own
 * products use (ifHaveType/ifHaveVerb) rather than a role-name match: a
 * schema only appears in the user's already-fetched list when the API
 * server's own RBAC resolution allows it, so this is automatically correct
 * for inherited custom roles and group principals.
 *
 * 'collection' checks collectionMethods (list/create, no specific object);
 * 'resource' checks resourceMethods (get/update/delete on a specific object).
 */
export function hasAifVerb(
  store: RancherStore,
  resource: 'aiworkloads' | 'blueprints' | 'blueprintcatalogs' | 'settings',
  method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE',
  scope: 'collection' | 'resource' = 'collection',
): boolean {
  if (!store.getters) return false;

  try {
    if (isAdminUser(store.getters)) return true;

    const schema = store.getters['management/schemaFor'](AIF_SCHEMA_ID[resource], false, false);
    const methods: string[] = (scope === 'collection' ? schema?.collectionMethods : schema?.resourceMethods) || [];

    return methods.map((m: string) => m.toUpperCase()).includes(method);
  } catch {
    return false;
  }
}

let currentUserIdPromise: Promise<string | null> | null = null;

/**
 * The logged-in user's Rancher user ID (e.g. "u-abc"), from Rancher's "me"
 * user. The operator records this ID on the Blueprint versions a user creates
 * (ai-factory.suse.com/created-by); the shell's login principal is a different
 * value for external auth providers, so it can't be compared directly.
 * Resolves to null when Rancher can't be asked, so callers fail closed.
 * Asked once per page load.
 */
export function currentUserId(store: Dispatchable): Promise<string | null> {
  if (!currentUserIdPromise) {
    currentUserIdPromise = (async() => {
      try {
        const resp: any = await store.dispatch('rancher/request', { url: '/v3/users?me=true' });
        const body = resp?.data && !Array.isArray(resp.data) ? resp.data : resp;
        const id = body?.data?.[0]?.id;

        return typeof id === 'string' && id ? id : null;
      } catch {
        return null;
      }
    })();
  }

  return currentUserIdPromise;
}

/** Test hook: forget the cached user ID. */
export function resetCurrentUserIdCache(): void {
  currentUserIdPromise = null;
}

// Same 30s limit the Rancher shell uses when it waits for managementReady.
export const MANAGEMENT_READY_TIMEOUT_MS = 30000;

/**
 * Thrown by canAccessExtension when the management store does not load within
 * the timeout, so callers can tell "could not check" apart from "denied".
 */
export class ManagementNotReadyError extends Error {
  constructor() {
    super(`Management store not ready after ${ MANAGEMENT_READY_TIMEOUT_MS / 1000 }s`);
    this.name = 'ManagementNotReadyError';
  }
}

// Cached so the CRTB scan runs at most once per session. Invalidated on CRTB
// store changes so mid-session role revocations are caught on next navigation.
let cachedDecision: boolean | null = null;

// Shared by navigations that arrive while a check is running, so they reuse one
// managementReady watcher, one timer and one CRTB findAll.
let inFlight: Promise<boolean> | null = null;

export function invalidateAccessCache(): void {
  cachedDecision = null;
}

/**
 * Resolves true once Rancher has loaded the management store (root state.managementReady),
 * or false if it does not within the timeout. The access checks below read management
 * schemas, and isAdminUser throws "Schemas aren't loaded yet" when they are missing.
 * The nav guard can run before that, e.g. on the navigation right after creating a cluster.
 */
function waitForManagementReady(store: RancherStore, timeoutMs = MANAGEMENT_READY_TIMEOUT_MS): Promise<boolean> {
  if (store.state.managementReady) return Promise.resolve(true);

  return new Promise((resolve) => {
    const timer = setTimeout(() => {
      unwatch();
      resolve(false);
    }, timeoutMs);
    const unwatch = store.watch(
      (state) => state.managementReady,
      (ready) => {
        if (!ready) return;
        clearTimeout(timer);
        unwatch();
        resolve(true);
      }
    );
  });
}

async function resolveAccess(store: RancherStore): Promise<boolean> {
  if (!store.getters) return false;

  // Visibility requires some read access to AIF's own data — not a specific
  // cluster role. hasAifVerb's schema check is automatically correct for
  // inherited custom roles and group principals (see hasAifVerb's doc
  // comment), unlike the role-name/CRTB scan this replaces.
  return hasAifVerb(store, 'aiworkloads', 'GET') || hasAifVerb(store, 'settings', 'GET');
}

/**
 * Returns true if the current user is allowed to access the extension.
 * Result is cached for the session; invalidated when CRTBs change in the store
 * (role grants are often expressed via CRTBs, so a mid-session change is a
 * reasonable signal to re-check, even though the check itself no longer scans
 * CRTBs directly — see resolveAccess).
 * Waits for the management store first; if it never loads, rejects with
 * ManagementNotReadyError and caches nothing, so the next navigation checks again.
 * Concurrent calls share one in-flight check.
 *
 * Delegates to resolveAccess: admin fast path, then hasAifVerb against AIF's
 * own resources — schema-based, so correct for inherited custom roles and
 * group principals.
 */
export async function canAccessExtension(store: RancherStore): Promise<boolean> {
  if (cachedDecision !== null) return cachedDecision;
  if (inFlight) return inFlight;

  inFlight = (async () => {
    if (!(await waitForManagementReady(store))) throw new ManagementNotReadyError();
    cachedDecision = await resolveAccess(store);

    return cachedDecision;
  })().finally(() => {
    inFlight = null;
  });

  return inFlight;
}
