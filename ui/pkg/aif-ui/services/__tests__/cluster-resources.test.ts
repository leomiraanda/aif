import { describe, expect, it, vi } from 'vitest';
import { getClusterResourceMetrics } from '../cluster-resources';

// Store that answers SelfSubjectAccessReviews with `allowed`, the cluster
// lookup, and node/storage reads with one node.
function storeWith(allowed: boolean) {
  return {
    dispatch: vi.fn(async (action: string, opt: any) => {
      if (action === 'management/findAll') return [{ id: 'local', metadata: { name: 'local' } }];
      if (opt?.url?.includes('selfsubjectaccessreviews')) return { status: { allowed } };
      if (opt?.url?.includes('/nodes')) {
        return { data: [{ metadata: { name: 'n1' }, status: { allocatable: { cpu: '4', memory: '8Gi' } } }] };
      }

      return { data: [] };
    }),
  };
}

const reads = (store: ReturnType<typeof storeWith>) => store.dispatch.mock.calls
  .map(([, opt]) => opt?.url as string | undefined)
  .filter((url) => url && !url.includes('selfsubjectaccessreviews') && /\/(nodes|storageclasses)/.test(url));

describe('getClusterResourceMetrics access checks', () => {
  it('skips node, metrics and storage-class reads when the user cannot list them, and says so', async () => {
    const store = storeWith(false);

    const summary = await getClusterResourceMetrics(store, 'local');

    expect(reads(store)).toEqual([]);
    expect(summary.nodeAccess).toBe(false);
    expect(summary.statusMessage).toMatch(/no access/i);
  });

  it('reads node data when the user can list nodes', async () => {
    const store = storeWith(true);

    const summary = await getClusterResourceMetrics(store, 'local');

    expect(reads(store).length).toBeGreaterThan(0);
    expect(summary.nodeAccess).toBe(true);
    expect(summary.nodeCount).toBe(1);
  });
});
