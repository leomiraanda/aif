import { describe, expect, it } from 'vitest';
import { buildFleetBundleYAML } from '../fleet-bundle';

const COMBINED = 'suse-ai-pull-combined';
const BROWSER_CREATED = 'suse-ai-pull-secret-registry-suse-com';
const STALE_LEGACY = 'suse-ai-pull-secret-dp-apps-rancher-io';

describe('Fleet pull secret values', () => {
  it.each(['network-operator', 'gpu-operator', 'k8s-nim-operator'])('uses %s value shapes in the GitOps output', (chartName) => {
    const params = {
      bundleName: 'operator-test', release: 'operator-test', chartRepo: 'nvidia', chartName,
      chartVersion: '1.0.0', chartRepoUrl: 'https://helm.ngc.nvidia.com/nvidia',
      values: {}, targetClusterIds: ['local'], targetNamespace: 'ns', library: 'nvidia' as const,
    };
    const output = JSON.parse(buildFleetBundleYAML({ ...params, helmSecretName: null, pullSecretNames: [] }));

    const values = output.spec.helm.values;
    expect(values.imagePullSecrets).toEqual([{ name: 'ngc-secret' }]);
    if (chartName === 'k8s-nim-operator') {
      expect(values.operator?.image?.pullSecrets).toEqual(['ngc-secret']);
    } else {
      expect(values.operator?.image).toBeUndefined();
    }
    if (chartName === 'network-operator') {
      expect(values.operator?.imagePullSecrets).toEqual(['ngc-secret']);
    }
    expect(params.values).toEqual({});
  });

  it('buildFleetBundleYAML keeps user and requested pull secrets and drops stale legacy ones', () => {
    const doc = JSON.parse(buildFleetBundleYAML({
      bundleName:       'app-ns',
      release:          'app',
      chartName:        'app',
      chartVersion:     '1.0.0',
      chartRepoUrl:     'oci://registry.suse.com/ai/charts',
      helmSecretName:   null,
      values:           { global: { imagePullSecrets: ['my-mirror', STALE_LEGACY] } },
      pullSecretNames:  [BROWSER_CREATED],
      targetClusterIds: ['local'],
      targetNamespace:  'ns',
      library:          'suse-ai',
    }));

    const values = doc.spec.helm.values;
    expect(values.global.imagePullSecrets).toEqual(['my-mirror', { name: COMBINED }, { name: BROWSER_CREATED }]);
    expect(values.imagePullSecrets).toEqual([{ name: COMBINED }, { name: BROWSER_CREATED }]);
  });
});
