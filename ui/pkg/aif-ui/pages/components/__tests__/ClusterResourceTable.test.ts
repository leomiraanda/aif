// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import type { ComponentCustomProperties } from 'vue';
import ClusterResourceTable from '../ClusterResourceTable.vue';
import { getAllClusterResourceMetrics, type ClusterResourceSummary } from '../../../services/cluster-resources';

vi.mock('../../../services/cluster-resources', async (original) => ({
  ...await original<typeof import('../../../services/cluster-resources')>(),
  getAllClusterResourceMetrics: vi.fn(),
}));
vi.mock('../../../services/rancher-apps', () => ({ getAllClusters: vi.fn().mockResolvedValue([]) }));

function summary(overrides: Partial<ClusterResourceSummary>): ClusterResourceSummary {
  return {
    clusterId:      'local',
    name:           'local',
    nodeCount:      0,
    resources:      { cpu: { used: 0, total: 0 }, memory: { used: 0, total: 0 } },
    status:         'ready',
    storageClasses: [],
    lastUpdated:    new Date(),
    nodes:          [],
    ...overrides,
  };
}

async function mountTable(clusters: ClusterResourceSummary[]) {
  vi.mocked(getAllClusterResourceMetrics).mockResolvedValue(clusters);
  const wrapper = mount(ClusterResourceTable, {
    props:  { selectedClusters: ['local'] },
    global: {
      config: { globalProperties: { $store: { dispatch: vi.fn(), getters: {} } } as unknown as ComponentCustomProperties },
      stubs:  { Checkbox: true, PercentageBar: true, StatusBadge: true },
    },
  });

  await flushPromises();

  return wrapper;
}

describe('ClusterResourceTable', () => {
  it('shows "No access" for CPU and memory when the user cannot list nodes', async () => {
    const wrapper = await mountTable([summary({ nodeAccess: false })]);

    expect(wrapper.find('td.col-cpu').text()).toBe('No access');
    expect(wrapper.find('td.col-memory').text()).toBe('No access');
  });

  it('keeps "Unknown" when the user has access but no data came back', async () => {
    const wrapper = await mountTable([summary({ nodeAccess: true })]);

    expect(wrapper.find('td.col-cpu').text()).toBe('Unknown');
    expect(wrapper.find('td.col-memory').text()).toBe('Unknown');
  });
});
