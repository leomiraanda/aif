// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import type { ComponentCustomProperties } from 'vue';
import type { Router, RouteLocationNormalizedLoaded } from 'vue-router';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import yaml from 'js-yaml';
import AppWizard from '../AppWizard.vue';
import {
  createOrUpgradeApp, ensurePullSecretOnAllSAs, ensureRegistrySecretSimple, ensureServiceAccountPullSecret, fetchChartDefaultValues, fetchUserNamespaces, findChartInRepo, listChartVersions, listClusterRepos,
} from '../../../services/rancher-apps';
import { isManagedRepoName } from '../../../services/app-collection';
import { createAIWorkload, getRegistryStatus, updateAIWorkload } from '../../../utils/operator-api';
import { publishToFleetGit } from '../../../services/git-publish';
import { hasAifVerb } from '../../../utils/access';
import { installPermissionProblems } from '../../../utils/access-review';
import { persistLoad } from '../../../services/ui-persist';

vi.mock('../../../utils/access', () => ({ hasAifVerb: vi.fn().mockReturnValue(true) }));
vi.mock('../../../utils/access-review', () => ({ installPermissionProblems: vi.fn().mockResolvedValue([]) }));

vi.mock('../../../services/rancher-apps', async (original) => ({
  ...await original<typeof import('../../../services/rancher-apps')>(),
  fetchUserNamespaces:       vi.fn(),
  fetchChartDefaultValues:   vi.fn(),
  getAllClusters:            vi.fn().mockResolvedValue([]),
  inferClusterRepoForChart:  vi.fn().mockResolvedValue(null),
  getInstalledHelmDetails:   vi.fn().mockResolvedValue({}),
  findChartInRepo:           vi.fn().mockResolvedValue(null),
  listChartVersions:         vi.fn().mockResolvedValue([]),
  listClusterRepos:          vi.fn().mockResolvedValue([]),
  ensureNamespace:           vi.fn().mockResolvedValue(undefined),
  ensureRegistrySecretSimple:     vi.fn().mockResolvedValue('suse-ai-pull-secret-dp-apps-rancher-io'),
  ensureServiceAccountPullSecret: vi.fn().mockResolvedValue(undefined),
  ensurePullSecretOnAllSAs:       vi.fn().mockResolvedValue(undefined),
  createOrUpgradeApp:        vi.fn().mockResolvedValue({ upgraded: false }),
  waitForAppInstall:         vi.fn().mockResolvedValue(undefined),
}));
vi.mock('../../../services/fleet-bundle', async (original) => ({
  ...await original<typeof import('../../../services/fleet-bundle')>(),
  ensureAppCollectionPullSecrets: vi.fn().mockResolvedValue(undefined),
}));
vi.mock('../../../services/git-publish', () => ({ publishToFleetGit: vi.fn().mockResolvedValue('commit') }));
vi.mock('../../../services/app-collection', async (original) => ({
  ...await original<typeof import('../../../services/app-collection')>(),
  fetchSuseAiApps:   vi.fn().mockResolvedValue({ apps: [] }),
  isManagedRepoName: vi.fn().mockResolvedValue(false),
}));
vi.mock('../../../services/ui-persist', () => ({
  persistLoad: vi.fn((_key: string, fallback: unknown) => fallback), persistSave: vi.fn(), persistClear: vi.fn(),
}));
vi.mock('../../../utils/operator-api', () => ({
  listAIWorkloads:        vi.fn().mockResolvedValue({ items: [] }),
  getRegistryStatus:      vi.fn().mockResolvedValue({ applicationCollection: false, suseRegistry: false, nvidia: false }),
  getSettings:            vi.fn().mockResolvedValue({}),
  createAIWorkload:       vi.fn(),
  updateAIWorkload:       vi.fn(),
}));

const translations = yaml.load(readFileSync(path.resolve(__dirname, '../../../l10n/en-us.yaml'), 'utf8'));
// Interpolates {name} placeholders like Rancher's i18n/t does.
const t = (key: string, args?: Record<string, string>) => {
  const value = key.split('.').reduce<any>((v, part) => v?.[part], translations);

  return typeof value === 'string' && args ? value.replace(/\{(\w+)\}/g, (m, name) => args[name] ?? m) : value;
};
const RANDOM_NAMESPACE = /^coredns-[a-z0-9]{7}$/;
const mounted: ReturnType<typeof mount>[] = [];

async function setup(mode: 'install' | 'manage' = 'install', query: Record<string, string> = {}) {
  const store = { getters: { 'i18n/t': t }, dispatch: vi.fn(), commit: vi.fn() };
  const router = { push: vi.fn() } as unknown as Router;
  const route = { params: { cluster: 'local' }, query } as unknown as RouteLocationNormalizedLoaded;
  const wrapper = mount(AppWizard, {
    props:  { slug: 'coredns', mode },
    global: {
      // Cast like the route/router: the shell augments these with t, $t and $fetchState, which the wizards don't use.
      config: { globalProperties: { $store: store, $route: route, $router: router } as unknown as ComponentCustomProperties },
      stubs:  {
        Loading:       true,
        Banner:        { template: '<div><slot /></div>' },
        LabeledSelect: true,
        // ReviewStep uses the shell's global t(), which this harness doesn't provide.
        ReviewStep:    true,
      },
    },
  });
  mounted.push(wrapper);
  await flushPromises();
  return wrapper;
}

// wizardWith mounts the wizard for coredns from application-collection on
// the local cluster, ready to submit with deployType and values.
async function wizardWith(deployType: 'Helm' | 'FleetBundle' | 'GitOps', mode: 'install' | 'manage' = 'install', values: Record<string, any> = {}) {
  const query: Record<string, string> = mode === 'manage' ? { instanceName: 'coredns', instanceNamespace: 'coredns-system', instanceCluster: 'local' } : {};
  const wrapper = await setup(mode, query);
  const vm = wrapper.vm as any;
  Object.assign(vm.form, {
    chartRepo: 'application-collection', chartName: 'coredns', chartVersion: '1.0.0', clusters: ['local'], values,
  });
  await flushPromises();
  vm.form.deployType = deployType;
  return vm;
}

const namespaceInput = (wrapper: ReturnType<typeof mount>) => (wrapper.get('.ns-input').element as HTMLInputElement).value;

beforeEach(() => {
  vi.mocked(fetchUserNamespaces).mockReset().mockImplementation(async (_store, suggested) => (
    [suggested, 'team-a'].filter(Boolean).map((ns) => ({ label: ns, value: ns }))
  ));
});
afterEach(() => mounted.splice(0).forEach((wrapper) => wrapper.unmount()));

describe('app install wizard namespace', () => {
  it('suggests one random namespace and keeps it while the form re-renders', async () => {
    const wrapper = await setup();
    const suggested = namespaceInput(wrapper);
    expect(suggested).toMatch(RANDOM_NAMESPACE);
    expect(fetchUserNamespaces).toHaveBeenCalledTimes(1);
    expect(fetchUserNamespaces).toHaveBeenCalledWith(expect.anything(), suggested);

    await wrapper.get('.labeled-input input').setValue('coredns-2');
    await flushPromises();

    expect((wrapper.get('.labeled-input input').element as HTMLInputElement).value).toBe('coredns-2');
    expect(namespaceInput(wrapper)).toBe(suggested);
  });

  it('suggests a different namespace for each install', async () => {
    const first = namespaceInput(await setup());
    const second = namespaceInput(await setup());
    expect(second).toMatch(RANDOM_NAMESPACE);
    expect(second).not.toBe(first);
  });

  it('keeps the namespace of the managed deployment', async () => {
    const wrapper = await setup('manage', { instanceName: 'coredns', instanceNamespace: 'coredns-system', instanceCluster: 'local' });
    expect(namespaceInput(wrapper)).toBe('coredns-system');
    expect(fetchUserNamespaces).toHaveBeenCalledWith(expect.anything(), 'coredns-system');
  });
});

describe('app install wizard version from the detail panel', () => {
  const selectedVersion = (wrapper: ReturnType<typeof mount>) => wrapper.findComponent({ name: 'BasicInfoStep' }).props('form').chartVersion;

  beforeEach(() => {
    vi.mocked(isManagedRepoName).mockResolvedValue(true);
    vi.mocked(findChartInRepo).mockResolvedValue({ chartName: 'coredns', version: '2.0.0' });
    vi.mocked(listChartVersions).mockResolvedValue(['2.0.0', '1.5.0', '1.0.0']);
  });
  afterEach(() => vi.mocked(isManagedRepoName).mockResolvedValue(false));

  it('preselects the version passed in the URL', async () => {
    const wrapper = await setup('install', { repo: 'repo-a', version: '1.5.0' });

    expect(selectedVersion(wrapper)).toBe('1.5.0');
  });

  it('keeps the latest version when the URL version is not offered by the repository', async () => {
    const wrapper = await setup('install', { repo: 'repo-a', version: '9.9.9' });

    expect(selectedVersion(wrapper)).toBe('2.0.0');
  });

  it('keeps the latest version when no version is passed', async () => {
    const wrapper = await setup('install', { repo: 'repo-a' });

    expect(selectedVersion(wrapper)).toBe('2.0.0');
  });
});

describe('app wizard image pull secrets', () => {
  const ALL_CONFIGURED = { applicationCollection: true, suseRegistry: true, nvidia: true };
  const COMBINED = 'suse-ai-pull-combined';
  const LEGACY = 'suse-ai-pull-secret-dp-apps-rancher-io';

  beforeEach(() => {
    vi.mocked(listClusterRepos).mockResolvedValue([
      { metadata: { name: 'application-collection' }, spec: { url: 'oci://dp.apps.rancher.io/charts' } },
    ] as any);
    vi.mocked(getRegistryStatus).mockReset().mockResolvedValue(ALL_CONFIGURED);
    vi.mocked(ensureRegistrySecretSimple).mockClear();
    vi.mocked(publishToFleetGit).mockClear();
    vi.mocked(createOrUpgradeApp).mockClear();
    vi.mocked(ensureServiceAccountPullSecret).mockClear();
    vi.mocked(ensurePullSecretOnAllSAs).mockClear();
  });
  afterEach(() => vi.mocked(listClusterRepos).mockResolvedValue([]));

  it('puts the operator secret in the values of a local Helm install', async () => {
    const vm = await wizardWith('Helm');
    await vm.submit();
    await flushPromises();

    expect(ensureRegistrySecretSimple).not.toHaveBeenCalled();
    expect(createOrUpgradeApp).toHaveBeenCalled();
    const values = vi.mocked(createOrUpgradeApp).mock.calls[0][5] as Record<string, any>;
    expect(values.imagePullSecrets).toEqual([{ name: COMBINED }]);
    expect(values.global.imagePullSecrets).toEqual([{ name: COMBINED }]);
  });

  it('attaches ngc-secret to service accounts for an NVIDIA chart on the Helm path, without the generic pull-secret list', async () => {
    vi.mocked(listClusterRepos).mockResolvedValue([
      { metadata: { name: 'nvidia' }, spec: { url: 'https://helm.ngc.nvidia.com/nim' } },
    ] as any);
    vi.mocked(getRegistryStatus).mockResolvedValue({ applicationCollection: false, suseRegistry: false, nvidia: true });
    const vm = await wizardWith('Helm');
    vm.form.chartRepo = 'nvidia';
    await vm.submit();
    await flushPromises();

    expect(ensureRegistrySecretSimple).not.toHaveBeenCalled();
    const values = vi.mocked(createOrUpgradeApp).mock.calls[0][5] as Record<string, any>;
    // Only the NVIDIA-specific refs (injectNvidiaPullSecretRefs) reach the values;
    // the generic suse-ai list (incl. global.imagePullSecrets) is not applied.
    expect(values.imagePullSecrets).toEqual([{ name: 'ngc-secret' }]);
    expect(values.global.imagePullSecrets).toBeUndefined();
    expect(values.global.ngcImagePullSecretName).toBe('ngc-secret');
    expect(JSON.stringify(values)).not.toContain(COMBINED);
    const attached = vi.mocked(ensureServiceAccountPullSecret).mock.calls.map(c => c[4]);
    expect(attached.length).toBeGreaterThan(0);
    expect(new Set(attached)).toEqual(new Set(['ngc-secret']));
    expect(ensurePullSecretOnAllSAs).toHaveBeenCalledWith(expect.anything(), 'local', expect.any(String), 'ngc-secret');
    expect(ensurePullSecretOnAllSAs).not.toHaveBeenCalledWith(expect.anything(), expect.anything(), expect.anything(), COMBINED);
  });

  it('passes the operator secret to a GitOps install without creating secrets', async () => {
    const vm = await wizardWith('GitOps');
    await vm.submit();

    expect(ensureRegistrySecretSimple).not.toHaveBeenCalled();
    expect(publishToFleetGit).toHaveBeenCalledWith(expect.objectContaining({ pullSecretNames: [COMBINED] }));
  });

  it.each(['install', 'manage'] as const)('injects NIM Operator pull secrets on a direct Helm %s with minimal values', async (mode) => {
    vi.mocked(listClusterRepos).mockResolvedValue([
      { metadata: { name: 'nvidia' }, spec: { url: 'https://helm.ngc.nvidia.com/nvidia' } },
    ] as any);
    const vm = await wizardWith('Helm', mode);
    vm.form.chartRepo = 'nvidia';
    vm.form.chartName = 'k8s-nim-operator';
    await vm.submit();
    await flushPromises();

    expect(createOrUpgradeApp).toHaveBeenCalledTimes(1);
    const values = vi.mocked(createOrUpgradeApp).mock.calls[0][5] as Record<string, any>;
    expect(values.operator?.image?.pullSecrets).toEqual(['ngc-secret']);
    expect(values.imagePullSecret).toEqual({ create: false, name: 'ngc-secret' });
  });

  it.each(['install', 'manage'] as const)('keeps Network Operator image defaults and uses string secret names on a direct Helm %s', async (mode) => {
    vi.mocked(listClusterRepos).mockResolvedValue([
      { metadata: { name: 'nvidia' }, spec: { url: 'https://helm.ngc.nvidia.com/nvidia' } },
    ] as any);
    const vm = await wizardWith('Helm', mode, { operator: { repository: 'registry.internal.example/nvidia' } });
    vm.form.chartRepo = 'nvidia';
    vm.form.chartName = 'network-operator';
    await vm.submit();
    await flushPromises();

    expect(createOrUpgradeApp).toHaveBeenCalledTimes(1);
    const values = vi.mocked(createOrUpgradeApp).mock.calls[0][5] as Record<string, any>;
    expect(values.operator).toEqual({ repository: 'registry.internal.example/nvidia', imagePullSecrets: ['ngc-secret'] });
  });

  it('passes only the operator secret on a GitOps upgrade', async () => {
    const vm = await wizardWith('GitOps', 'manage', { imagePullSecrets: [{ name: LEGACY }] });
    await vm.submit();

    expect(ensureRegistrySecretSimple).not.toHaveBeenCalled();
    expect(publishToFleetGit).toHaveBeenCalledWith(expect.objectContaining({ pullSecretNames: [COMBINED] }));
  });

  it('replaces a legacy per-registry secret with the operator secret on a local Helm upgrade', async () => {
    const legacy = [{ name: LEGACY }];
    const vm = await wizardWith('Helm', 'manage', { imagePullSecrets: legacy, global: { imagePullSecrets: legacy } });
    await vm.submit();
    await flushPromises();

    expect(ensureRegistrySecretSimple).not.toHaveBeenCalled();
    expect(createOrUpgradeApp).toHaveBeenCalled();
    const call = vi.mocked(createOrUpgradeApp).mock.calls[0];
    expect(call[6]).toBe('upgrade');
    const values = call[5] as Record<string, any>;
    expect(values.imagePullSecrets).toEqual([{ name: COMBINED }]);
    expect(values.global.imagePullSecrets).toEqual([{ name: COMBINED }]);
  });

  it('keeps a user pull secret and drops the legacy one on a local Helm upgrade', async () => {
    const vm = await wizardWith('Helm', 'manage', { imagePullSecrets: [{ name: 'my-mirror' }, { name: 'suse-ai-pull-secret-x' }] });
    await vm.submit();
    await flushPromises();

    const call = vi.mocked(createOrUpgradeApp).mock.calls[0];
    expect(call[6]).toBe('upgrade');
    const values = call[5] as Record<string, any>;
    expect(values.imagePullSecrets).toEqual([{ name: 'my-mirror' }, { name: COMBINED }]);
    expect(values.global.imagePullSecrets).toEqual([{ name: COMBINED }]);
  });

  it('keeps a user pull secret on a local Helm install', async () => {
    const vm = await wizardWith('Helm', 'install', { global: { imagePullSecrets: ['my-mirror'] } });
    await vm.submit();
    await flushPromises();

    const values = vi.mocked(createOrUpgradeApp).mock.calls[0][5] as Record<string, any>;
    expect(values.global.imagePullSecrets).toEqual(['my-mirror', { name: COMBINED }]);
    expect(values.imagePullSecrets).toEqual([{ name: COMBINED }]);
  });

  it('keeps a local Helm upgrade going with the values unchanged when the registry status is unavailable', async () => {
    vi.mocked(getRegistryStatus).mockRejectedValue(new Error('operator down'));
    const legacy = [{ name: LEGACY }];
    const vm = await wizardWith('Helm', 'manage', { imagePullSecrets: legacy, global: { imagePullSecrets: legacy } });
    await vm.submit();
    await flushPromises();

    const call = vi.mocked(createOrUpgradeApp).mock.calls[0];
    expect(call[6]).toBe('upgrade');
    const values = call[5] as Record<string, any>;
    expect(values.imagePullSecrets).toEqual(legacy);
    expect(values.global.imagePullSecrets).toEqual(legacy);
  });

  it('shows the operator secret in the Configuration values when a registry is configured', async () => {
    const vm = await wizardWith('FleetBundle');
    await vm.resolvePullSecretNames();

    expect(vm.form.values.imagePullSecrets).toEqual([{ name: COMBINED }]);
    expect(vm.form.values.global.imagePullSecrets).toEqual([{ name: COMBINED }]);
  });

  it('acknowledges a defaults reset only after restoring the operator pull secrets', async () => {
    const vm = await wizardWith('FleetBundle', 'install', { previous: true });
    vi.mocked(fetchChartDefaultValues).mockResolvedValueOnce('replicas: 2\n');
    const onLoaded = vi.fn((values: Record<string, unknown>) => {
      expect(values).toEqual({
        replicas: 2,
        imagePullSecrets: [{ name: COMBINED }],
        global: { imagePullSecrets: [{ name: COMBINED }] },
      });
    });

    await vm.onLoadDefaults(onLoaded);

    expect(onLoaded).toHaveBeenCalledTimes(1);
  });

  it('does not acknowledge a failed defaults reset', async () => {
    const vm = await wizardWith('FleetBundle', 'install', { previous: true });
    vi.mocked(fetchChartDefaultValues).mockRejectedValueOnce(new Error('offline'));
    const onLoaded = vi.fn();

    await vm.onLoadDefaults(onLoaded);

    expect(onLoaded).not.toHaveBeenCalled();
    expect(vm.form.values.previous).toBe(true);
    expect(vm.error).toContain('offline');
  });

  it('keeps a user pull secret in the Configuration values', async () => {
    const vm = await wizardWith('FleetBundle', 'manage', { imagePullSecrets: [{ name: 'my-mirror' }, { name: LEGACY }] });
    await vm.resolvePullSecretNames();

    expect(vm.form.values.imagePullSecrets).toEqual([{ name: 'my-mirror' }, { name: COMBINED }]);
    expect(vm.form.values.global.imagePullSecrets).toEqual([{ name: COMBINED }]);
  });

  it('leaves imagePullSecrets unset when no registry is configured', async () => {
    vi.mocked(getRegistryStatus).mockResolvedValue({ applicationCollection: false, suseRegistry: false, nvidia: false });
    const vm = await wizardWith('FleetBundle');
    await vm.resolvePullSecretNames();

    expect(vm.form.values.imagePullSecrets).toBeUndefined();
    expect(vm.form.values.global).toBeUndefined();
  });

  it('keeps a GitOps install going with no pull secret names when the registry status is unavailable', async () => {
    vi.mocked(getRegistryStatus).mockRejectedValue(new Error('operator down'));
    const vm = await wizardWith('GitOps');
    await vm.submit();

    expect(publishToFleetGit).toHaveBeenCalledWith(expect.objectContaining({ pullSecretNames: [] }));
  });
});

describe('app wizard FleetBundle strategy only records the workload', () => {
  const PENDING = { phase: 'Pending', clusterStatuses: [] };

  beforeEach(() => {
    vi.mocked(listClusterRepos).mockResolvedValue([{
      metadata: { name: 'application-collection' },
      spec:     { url: 'oci://dp.apps.rancher.io/charts', clientSecret: { name: 'repo-auth', namespace: 'cattle-system' } },
    }] as any);
    vi.mocked(getRegistryStatus).mockReset().mockResolvedValue({ applicationCollection: true, suseRegistry: true, nvidia: true });
    vi.mocked(createAIWorkload).mockReset();
    vi.mocked(updateAIWorkload).mockReset();
    vi.mocked(ensureRegistrySecretSimple).mockClear();
    vi.mocked(createOrUpgradeApp).mockClear();
  });
  afterEach(() => vi.mocked(listClusterRepos).mockResolvedValue([]));

  const fleetOrSecretRequests = (vm: any) => vm.$store.dispatch.mock.calls
    .filter(([, req]: [string, any]) => /fleet\.cattle\.io|\/helmops|\/secrets/.test(req?.url || ''));

  async function fleetWizard(mode: 'install' | 'manage' = 'install', clusters = ['local']) {
    const vm = await wizardWith('FleetBundle', mode, { replicas: 2 });
    vm.form.clusters = clusters;
    await flushPromises();
    vm.$store.dispatch.mockClear();
    return vm;
  }

  it('creates one AIWorkload per cluster on install, and no Fleet or Secret request', async () => {
    const vm = await fleetWizard('install', ['local', 'c-1']);
    await vm.submit();
    await flushPromises();

    expect(createAIWorkload).toHaveBeenCalledTimes(2);
    for (const clusterId of ['local', 'c-1']) {
      expect(createAIWorkload).toHaveBeenCalledWith(vm.form.namespace, `coredns-${ clusterId }`, expect.objectContaining({
        deployStrategy:   'FleetBundle',
        targetClusters:   [clusterId],
        componentValues:  [{ componentName: 'coredns', values: {
          replicas: 2, imagePullSecrets: [{ name: 'suse-ai-pull-combined' }], global: { imagePullSecrets: [{ name: 'suse-ai-pull-combined' }] },
        } }],
        fleetBundleNames: [expect.stringContaining(clusterId)],
      }), PENDING);
    }
    expect(fleetOrSecretRequests(vm)).toEqual([]);
    expect(ensureRegistrySecretSimple).not.toHaveBeenCalled();
    expect(vm.installProgress.map((p: any) => p.status)).toEqual(['success', 'success']);
  });

  it('updates the AIWorkload on upgrade, and makes no Fleet or Secret request', async () => {
    const vm = await fleetWizard('manage');
    await vm.submit();
    await flushPromises();

    expect(updateAIWorkload).toHaveBeenCalledTimes(1);
    expect(updateAIWorkload).toHaveBeenCalledWith('coredns-system', 'coredns-local', expect.objectContaining({
      deployStrategy: 'FleetBundle', fleetBundleNames: [expect.any(String)],
    }), PENDING);
    expect(createAIWorkload).not.toHaveBeenCalled();
    expect(fleetOrSecretRequests(vm)).toEqual([]);
    expect(ensureRegistrySecretSimple).not.toHaveBeenCalled();
    expect(vm.installProgress.map((p: any) => p.status)).toEqual(['success']);
  });

  const recordedValues = (mock: typeof createAIWorkload) => vi.mocked(mock).mock.calls[0][2].componentValues![0].values as Record<string, any>;

  it.each([
    ['install', createAIWorkload],
    ['manage', updateAIWorkload],
  ] as const)('replaces a legacy per-registry secret with the operator secret in the recorded values (%s)', async (mode, record) => {
    const legacy = [{ name: 'suse-ai-pull-secret-dp-apps-rancher-io' }];
    const vm = await wizardWith('FleetBundle', mode, { imagePullSecrets: [{ name: 'my-mirror' }, ...legacy], global: { imagePullSecrets: legacy } });
    vm.$store.dispatch.mockClear();
    await vm.submit();
    await flushPromises();

    const values = recordedValues(record);
    expect(values.imagePullSecrets).toEqual([{ name: 'my-mirror' }, { name: 'suse-ai-pull-combined' }]);
    expect(values.global.imagePullSecrets).toEqual([{ name: 'suse-ai-pull-combined' }]);
    expect(fleetOrSecretRequests(vm)).toEqual([]);
    expect(ensureRegistrySecretSimple).not.toHaveBeenCalled();
  });

  it('records the values unchanged when the registry status is unavailable', async () => {
    vi.mocked(getRegistryStatus).mockRejectedValue(new Error('operator down'));
    const vm = await fleetWizard();
    await vm.submit();
    await flushPromises();

    expect(recordedValues(createAIWorkload)).toEqual({ replicas: 2 });
    expect(vm.error).toBeNull();
  });

  it('marks only the cluster whose AIWorkload could not be created as failed', async () => {
    vi.mocked(createAIWorkload).mockImplementation(async (_ns, name) => {
      if (name === 'coredns-c-1') throw new Error('forbidden');
      return {} as any;
    });
    const vm = await fleetWizard('install', ['local', 'c-1']);
    await vm.submit();
    await flushPromises();

    expect(vm.installProgress.map((p: any) => p.status)).toEqual(['success', 'failed']);
    expect(vm.installProgress[1].error).toBe('forbidden');
    expect(vm.error).toContain('1 of 2');
  });

  it('reports a failed upgrade when the AIWorkload cannot be updated', async () => {
    vi.mocked(updateAIWorkload).mockRejectedValue(new Error('forbidden'));
    const vm = await fleetWizard('manage');
    await vm.submit();
    await flushPromises();

    expect(vm.installProgress.map((p: any) => p.status)).toEqual(['failed']);
    expect(vm.error).toContain('forbidden');
  });

  it.each(['onProgressModalRetryFailed', 'onProgressModalRetryAll'])('%s records the workload again instead of installing from the browser', async (retry) => {
    vi.mocked(createAIWorkload).mockRejectedValueOnce(new Error('operator down'));
    const vm = await fleetWizard();
    await vm.submit();
    await flushPromises();
    expect(vm.installProgress[0].status).toBe('failed');

    await vm[retry]();
    await flushPromises();

    expect(createAIWorkload).toHaveBeenCalledTimes(2);
    expect(createOrUpgradeApp).not.toHaveBeenCalled();
    expect(fleetOrSecretRequests(vm)).toEqual([]);
    expect(vm.installProgress[0].status).toBe('success');
    expect(vm.error).toBeNull();
  });

  it('retries a failed upgrade by updating the AIWorkload again', async () => {
    vi.mocked(updateAIWorkload).mockRejectedValueOnce(new Error('operator down'));
    const vm = await fleetWizard('manage');
    await vm.submit();
    await flushPromises();

    await vm.onProgressModalRetryAll();
    await flushPromises();

    expect(updateAIWorkload).toHaveBeenCalledTimes(2);
    expect(createOrUpgradeApp).not.toHaveBeenCalled();
    expect(vm.installProgress[0].status).toBe('success');
  });
});

describe('app wizard console logging', () => {
  const SECRET = 'sk-typed-into-the-values-form';

  beforeEach(() => {
    vi.mocked(getRegistryStatus).mockReset().mockResolvedValue({ applicationCollection: false, suseRegistry: false, nvidia: false });
    vi.mocked(createOrUpgradeApp).mockClear();
  });

  // Values typed into a chart's form (API keys, tokens) end up in devtools
  // history and in HAR files or screenshots shared for support.
  it.each([
    ['install', 'install'],
    ['upgrade', 'manage'],
  ] as const)('does not log the chart values on a local Helm %s', async (_action, mode) => {
    const log = vi.spyOn(console, 'log').mockImplementation(() => {});
    try {
      const vm = await wizardWith('Helm', mode, { apiKey: SECRET });
      await vm.submit();
      await flushPromises();

      expect(createOrUpgradeApp).toHaveBeenCalled();
      expect((vm.form.values as Record<string, any>).apiKey).toBe(SECRET);
      expect(JSON.stringify(log.mock.calls)).not.toContain(SECRET);
    } finally {
      log.mockRestore();
    }
  });
});

describe('Install permission gating', () => {
  it('disables the Install button for a user without create on aiworkloads, even with a ready wizard step', async () => {
    vi.mocked(hasAifVerb).mockReturnValue(false);

    const wrapper = await setup('install');

    expect((wrapper.vm as any).canCreateWorkload).toBe(false);
  });

  it('enables the Install button for a user with create on aiworkloads', async () => {
    vi.mocked(hasAifVerb).mockReturnValue(true);

    const wrapper = await setup('install');

    expect((wrapper.vm as any).canCreateWorkload).toBe(true);
  });
});

describe('GitOps strategy requires settings write access (git publish)', () => {
  it('disables Install for GitOps when the user lacks update on settings, even with create on aiworkloads', async () => {
    vi.mocked(hasAifVerb).mockImplementation((_store, resource) => resource === 'aiworkloads');

    const wrapper = await setup('install');
    (wrapper.vm as any).form.deployType = 'GitOps';
    await flushPromises();

    expect((wrapper.vm as any).canCreateWorkload).toBe(false);
  });

  it('does not require settings access for Helm/FleetBundle strategies', async () => {
    vi.mocked(hasAifVerb).mockImplementation((_store, resource) => resource === 'aiworkloads');

    const wrapper = await setup('install');
    (wrapper.vm as any).form.deployType = 'FleetBundle';
    await flushPromises();

    expect((wrapper.vm as any).canCreateWorkload).toBe(true);
  });
});

describe('Review step: install permission pre-check', () => {
  it('shows what is missing and blocks Install when a target cluster denies the namespace', async () => {
    vi.mocked(hasAifVerb).mockReturnValue(true);
    vi.mocked(installPermissionProblems).mockResolvedValueOnce([{ clusterId: 'c-denied', reason: 'namespace' }]);

    const wrapper = await setup('install');
    const vm = wrapper.vm as any;
    vm.currentStep = 3;
    await flushPromises();

    const banner = wrapper.find('[data-testid="install-permission-problems"]');
    expect(banner.exists()).toBe(true);
    expect(banner.text()).toContain('c-denied');
    expect(vm.installBlocked).toBe(true);
  });

  it('shows nothing and does not block when every check passes', async () => {
    vi.mocked(hasAifVerb).mockReturnValue(true);
    vi.mocked(installPermissionProblems).mockResolvedValueOnce([]);

    const wrapper = await setup('install');
    const vm = wrapper.vm as any;
    vm.currentStep = 3;
    await flushPromises();

    expect(wrapper.find('[data-testid="install-permission-problems"]').exists()).toBe(false);
    expect(vm.installBlocked).toBe(false);
  });
});

describe('Review step: cluster ownership', () => {
  it('explains that only Cluster Owners can deploy to a cluster', async () => {
    vi.mocked(hasAifVerb).mockReturnValue(true);
    vi.mocked(installPermissionProblems).mockResolvedValueOnce([{ clusterId: 'c-x', reason: 'cluster-owner' }]);

    const wrapper = await setup('install');
    (wrapper.vm as any).currentStep = 3;
    await flushPromises();

    const banner = wrapper.find('[data-testid="install-permission-problems"]').text();
    expect(banner).toContain('c-x');
    expect(banner).toContain('Cluster Owner');
  });

  it('shows the problems as plain lines above the review summary, not as a bulleted list', async () => {
    vi.mocked(hasAifVerb).mockReturnValue(true);
    vi.mocked(installPermissionProblems).mockResolvedValueOnce([{ clusterId: 'c-x', reason: 'cluster-owner' }]);

    const wrapper = await setup('install');
    (wrapper.vm as any).currentStep = 3;
    await flushPromises();

    const banner = wrapper.find('[data-testid="install-permission-problems"]');
    expect(banner.find('li').exists()).toBe(false);
    const summary = wrapper.find('review-step-stub');
    expect(summary.exists()).toBe(true);
    expect(banner.element.compareDocumentPosition(summary.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('runs the check when the wizard is restored straight onto the Review step', async () => {
    vi.mocked(hasAifVerb).mockReturnValue(true);
    vi.mocked(installPermissionProblems).mockResolvedValueOnce([{ clusterId: 'c-x', reason: 'cluster-owner' }]);
    vi.mocked(persistLoad).mockImplementation(((key: string, fallback: unknown) =>
      key === 'install.coredns' ? { step: 3, form: { clusters: ['c-x'] } } : fallback) as typeof persistLoad);

    try {
      const wrapper = await setup('install');

      expect((wrapper.vm as any).currentStep).toBe(3);
      expect(wrapper.find('[data-testid="install-permission-problems"]').exists()).toBe(true);
      expect((wrapper.vm as any).installBlocked).toBe(true);
    } finally {
      vi.mocked(persistLoad).mockImplementation(((_key: string, fallback: unknown) => fallback) as typeof persistLoad);
    }
  });
});
