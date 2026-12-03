import { describe, expect, it, vi } from 'vitest';
import { canI, clusterOwnershipProblems, installPermissionProblems } from '../access-review';

// Ownership reviews ask about Rancher Cluster objects.
const isOwnership = (attrs: any) => attrs.resource === 'clusters';

// Store whose SSAR answers come from `allow(url, attrs)`.
function storeAllowing(allow: (url: string, attrs: any) => boolean) {
  return {
    dispatch: vi.fn(async (_action: string, opt: any) => ({
      status: { allowed: allow(opt.url, opt.data.spec.resourceAttributes) },
    })),
  };
}

describe('canI', () => {
  it('posts a SelfSubjectAccessReview to the given cluster and returns its answer', async () => {
    const store = storeAllowing(() => true);

    await expect(canI(store, {
      clusterId: 'c-abc', verb: 'create', group: '', resource: 'secrets', namespace: 'team-a',
    })).resolves.toBe(true);

    expect(store.dispatch).toHaveBeenCalledWith('rancher/request', expect.objectContaining({
      url:    '/k8s/clusters/c-abc/apis/authorization.k8s.io/v1/selfsubjectaccessreviews',
      method: 'POST',
      data:   expect.objectContaining({
        kind: 'SelfSubjectAccessReview',
        spec: { resourceAttributes: { verb: 'create', group: '', resource: 'secrets', namespace: 'team-a' } },
      }),
    }));
  });

  it('returns false when the review is denied', async () => {
    await expect(canI(storeAllowing(() => false), {
      clusterId: 'local', verb: 'create', group: '', resource: 'secrets', namespace: 'x',
    })).resolves.toBe(false);
  });

  it('fails closed when the review request itself fails', async () => {
    const store = { dispatch: vi.fn().mockRejectedValue(new Error('cluster unavailable')) };

    await expect(canI(store, {
      clusterId: 'c-down', verb: 'create', group: '', resource: 'secrets', namespace: 'x',
    })).resolves.toBe(false);
  });
});

describe('installPermissionProblems', () => {
  it('Helm: reports each target cluster where the user cannot create resources in the namespace', async () => {
    const store = storeAllowing((url, attrs) => isOwnership(attrs) || url.includes('/c-ok/'));

    const problems = await installPermissionProblems(store, {
      strategy: 'Helm', clusters: ['c-ok', 'c-denied'], namespace: 'team-a',
    });

    expect(problems).toHaveLength(1);
    expect(problems[0]).toMatchObject({ clusterId: 'c-denied', reason: 'namespace' });
  });

  it('Helm: no problems when every target cluster allows it', async () => {
    const problems = await installPermissionProblems(storeAllowing(() => true), {
      strategy: 'Helm', clusters: ['c-1', 'c-2'], namespace: 'team-a',
    });

    expect(problems).toEqual([]);
  });

  it('FleetBundle: checks HelmOp create in fleet-default on local for downstream targets', async () => {
    const store = storeAllowing((_url, attrs) => isOwnership(attrs));

    const problems = await installPermissionProblems(store, {
      strategy: 'FleetBundle', clusters: ['c-1'], namespace: 'team-a',
    });

    expect(store.dispatch).toHaveBeenCalledWith('rancher/request', expect.objectContaining({
      url:  '/k8s/clusters/local/apis/authorization.k8s.io/v1/selfsubjectaccessreviews',
      data: expect.objectContaining({
        spec: { resourceAttributes: { verb: 'create', group: 'fleet.cattle.io', resource: 'helmops', namespace: 'fleet-default' } },
      }),
    }));
    expect(problems).toEqual([expect.objectContaining({ clusterId: 'c-1', reason: 'fleet-workspace' })]);
  });

  it('FleetBundle: targeting local checks fleet-local and reports it as admin-only', async () => {
    const store = storeAllowing((_url, attrs) => isOwnership(attrs));

    const problems = await installPermissionProblems(store, {
      strategy: 'FleetBundle', clusters: ['local'], namespace: 'team-a',
    });

    expect(problems).toEqual([expect.objectContaining({ clusterId: 'local', reason: 'fleet-local' })]);
  });

  it('GitOps: only the ownership check runs (the operator publishes)', async () => {
    const store = storeAllowing(() => false);

    await expect(installPermissionProblems(store, {
      strategy: 'GitOps', clusters: ['c-1'], namespace: 'team-a',
    })).resolves.toEqual([{ clusterId: 'c-1', reason: 'cluster-owner' }]);
  });

  it('every strategy reports clusters the user does not own first', async () => {
    const store = storeAllowing((_url, attrs) => !isOwnership(attrs) || attrs.name !== 'c-x');

    const problems = await installPermissionProblems(store, {
      strategy: 'Helm', clusters: ['c-x', 'c-ok'], namespace: 'team-a',
    });

    expect(problems[0]).toEqual({ clusterId: 'c-x', reason: 'cluster-owner' });
  });
});

describe('clusterOwnershipProblems', () => {
  it('asks local whether the user may update each Rancher Cluster object', async () => {
    const store = storeAllowing(() => true);

    await expect(clusterOwnershipProblems(store, ['c-1'])).resolves.toEqual([]);
    expect(store.dispatch).toHaveBeenCalledWith('rancher/request', expect.objectContaining({
      url:  '/k8s/clusters/local/apis/authorization.k8s.io/v1/selfsubjectaccessreviews',
      data: expect.objectContaining({
        spec: { resourceAttributes: { verb: 'update', group: 'management.cattle.io', resource: 'clusters', name: 'c-1' } },
      }),
    }));
  });

  it('reports clusters the user does not own, each once', async () => {
    const store = storeAllowing((_url, attrs) => attrs.name !== 'c-x');

    await expect(clusterOwnershipProblems(store, ['c-x', 'c-ok', 'c-x'])).resolves.toEqual([
      { clusterId: 'c-x', reason: 'cluster-owner' },
    ]);
    expect(store.dispatch).toHaveBeenCalledTimes(2);
  });
});
