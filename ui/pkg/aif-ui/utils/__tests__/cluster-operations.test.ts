import { describe, expect, it, vi } from 'vitest';
import { getClusterCapabilities } from '../cluster-operations';

vi.mock('../../services/rancher-apps', () => ({ getClusters: vi.fn().mockResolvedValue([]) }));

describe('getClusterCapabilities', () => {
  it('defaults canAccessSecrets to false rather than assuming access, with no real cross-cluster permission check available', async () => {
    const store = { dispatch: vi.fn(), getters: {} };

    const capabilities = await getClusterCapabilities('downstream-1', store);

    expect(capabilities.canAccessSecrets).toBe(false);
  });
});
