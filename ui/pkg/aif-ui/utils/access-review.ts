import type { Dispatchable } from '../types/rancher-types';

export interface AccessCheck {
  clusterId:  string;
  verb:       string;
  group:      string;
  resource:   string;
  namespace?: string;
  name?:      string;
}

/**
 * Asks the cluster's own API server whether the signed-in user may perform an
 * action, with a SelfSubjectAccessReview (any authenticated user may create
 * one). Unlike the schema checks in access.ts, this works for any cluster and
 * any namespace, so it can check the target of an install before it starts.
 * Fails closed: a review that can't be made counts as "not allowed".
 */
export async function canI(store: Dispatchable, check: AccessCheck): Promise<boolean> {
  const { clusterId, ...attrs } = check;

  try {
    const res = await store.dispatch('rancher/request', {
      url:    `/k8s/clusters/${ encodeURIComponent(clusterId) }/apis/authorization.k8s.io/v1/selfsubjectaccessreviews`,
      method: 'POST',
      data:   {
        apiVersion: 'authorization.k8s.io/v1',
        kind:       'SelfSubjectAccessReview',
        spec:       { resourceAttributes: attrs },
      },
    });

    return res?.status?.allowed === true;
  } catch {
    return false;
  }
}

export type InstallPermissionReason = 'cluster-owner' | 'namespace' | 'fleet-workspace' | 'fleet-local';

export interface InstallPermissionProblem {
  clusterId: string;
  reason:    InstallPermissionReason;
}

/**
 * Clusters the user may not deploy to. Mirrors the operator's own check
 * (operator/internal/api/targets.go): deploying to a cluster requires update on
 * its Rancher Cluster object in local, which Rancher grants to Cluster Owners.
 */
export async function clusterOwnershipProblems(store: Dispatchable, clusters: string[]): Promise<InstallPermissionProblem[]> {
  const unique = [...new Set(clusters)];
  const results = await Promise.all(unique.map(async(clusterId) => ({
    clusterId,
    ok: await canI(store, {
      clusterId: 'local', verb: 'update', group: 'management.cattle.io', resource: 'clusters', name: clusterId,
    }),
  })));

  return results.filter((r) => !r.ok).map((r) => ({ clusterId: r.clusterId, reason: 'cluster-owner' as const }));
}

/**
 * Checks, before an install starts, the permissions it needs, so a missing
 * grant shows up as a clear message on the Review step instead of a 403
 * halfway through the install. Cluster ownership first (every strategy), then:
 *
 *  - Helm: the chart is installed with the user's own identity on each target
 *    cluster, so they need write access in the target namespace (Project
 *    Member or higher on its project). Checked with `create secrets`, which
 *    Helm needs for its release record.
 *  - FleetBundle: the UI creates a HelmOp in the Fleet workspace on local
 *    (fleet-local for the local cluster, fleet-default otherwise).
 *  - GitOps: the operator publishes; nothing more to check here (Settings
 *    access is gated by canCreateWorkload in AppWizard).
 */
export async function installPermissionProblems(
  store: Dispatchable,
  opts: { strategy: 'Helm' | 'FleetBundle' | 'GitOps'; clusters: string[]; namespace: string },
): Promise<InstallPermissionProblem[]> {
  const [ownership, strategy] = await Promise.all([
    clusterOwnershipProblems(store, opts.clusters),
    strategyPermissionProblems(store, opts),
  ]);

  return [...ownership, ...strategy];
}

async function strategyPermissionProblems(
  store: Dispatchable,
  opts: { strategy: 'Helm' | 'FleetBundle' | 'GitOps'; clusters: string[]; namespace: string },
): Promise<InstallPermissionProblem[]> {
  const { strategy, clusters, namespace } = opts;

  if (strategy === 'Helm') {
    const results = await Promise.all(clusters.map(async(clusterId) => ({
      clusterId,
      ok: await canI(store, { clusterId, verb: 'create', group: '', resource: 'secrets', namespace }),
    })));

    return results.filter((r) => !r.ok).map((r) => ({ clusterId: r.clusterId, reason: 'namespace' as const }));
  }

  if (strategy === 'FleetBundle') {
    const results = await Promise.all(clusters.map(async(clusterId) => {
      const workspace = clusterId === 'local' ? 'fleet-local' : 'fleet-default';

      return {
        clusterId,
        reason: (clusterId === 'local' ? 'fleet-local' : 'fleet-workspace') as InstallPermissionReason,
        ok:     await canI(store, {
          clusterId: 'local', verb: 'create', group: 'fleet.cattle.io', resource: 'helmops', namespace: workspace,
        }),
      };
    }));

    return results.filter((r) => !r.ok).map(({ clusterId, reason }) => ({ clusterId, reason }));
  }

  return [];
}
