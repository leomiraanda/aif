import { ensureRegistrySecretSimple } from './rancher-apps';
import { TIMEOUT_VALUES } from '../utils/constants';
import { capReleaseName, fnv1a32 } from '../utils/helm-release';
import { adaptPullSecretShapeForChart, mergeImagePullSecrets, OPERATOR_NVIDIA_PULL_SECRET, OPERATOR_SUSE_PULL_SECRET } from '../utils/pull-secrets';

// The operator-managed AppCollection ClusterRepo name. SUSE-registry charts
// frequently bundle subcharts whose container images come from AppCollection
// (e.g. litellm's postgresql at dp.apps.rancher.io). A chart that sets its own
// pod-spec imagePullSecrets makes Kubernetes IGNORE the ServiceAccount's
// imagePullSecrets, so AppCollection creds must be wired into the chart values
// directly — delivering them only via the SA is not enough.
const APP_COLLECTION_REPO_NAME = 'application-collection';

// OPERATOR_SUSE_PULL_SECRET is the operator-managed combined
// dockerconfigjson secret (see aif-operator combinedPullSecretName). It covers
// every configured registry (AppCollection, SUSE Registry, NVIDIA) in a single
// secret, and the operator delivers it to every target cluster+namespace. For
// suse-ai charts we reference THIS secret in the pod-spec imagePullSecrets
// rather than relying only on per-registry secrets, whose downstream writes can
// fail silently and break image pulls. Mirrors the operator's suseInjector.

// withCombinedPullSecret guarantees the operator-managed combined pull secret is
// referenced (first, de-duplicated) for suse-ai charts. No-op for other
// libraries so NVIDIA / custom / generic charts keep their existing handling.
function withCombinedPullSecret(names: string[], library?: 'suse-ai' | 'nvidia'): string[] {
  if (library !== 'suse-ai') {
    return names;
  }
  return [OPERATOR_SUSE_PULL_SECRET, ...names.filter(n => n !== OPERATOR_SUSE_PULL_SECRET)];
}

// BUNDLE_NAME_MAX is the K8s metadata.name (DNS-1123 label) limit a Fleet
// HelmOp/Bundle name must satisfy.
const BUNDLE_NAME_MAX = 63;

// capBundleName returns a valid DNS-1123 label (<=63 chars, no leading/trailing
// '-') for a Fleet HelmOp/Bundle name. A naive `.slice(0, 63)` can cut mid-
// segment and leave a TRAILING '-' (e.g. a long
// `suse-ai-<release>-<namespace>-c-skg6s` truncated to `...-system-c-`), which
// the API server rejects with "must start and end with an alphanumeric
// character". When truncation is needed we trim trailing '-' and append a
// deterministic FNV-1a/base36 suffix so distinct long names that share a prefix
// don't collide. Mirrors crNameForCluster and the operator's
// pullSecretBundleName. Inputs already valid and within the limit are unchanged.
function capBundleName(name: string): string {
  const safe = name.toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-+|-+$/g, '');
  if (safe.length <= BUNDLE_NAME_MAX) {
    return safe;
  }
  const hash = fnv1a32(safe).toString(36).slice(0, HELM_HASH_LEN);
  const head = safe.slice(0, BUNDLE_NAME_MAX - hash.length - 1).replace(/-+$/g, '');
  return head ? `${ head }-${ hash }` : hash;
}

// buildBundleName returns a deterministic Fleet HelmOp name for an app install.
export function buildBundleName(release: string, namespace: string): string {
  return capBundleName(`suse-ai-${ release }-${ namespace }`);
}

// buildBundleNameForCluster returns a per-cluster HelmOp name so two AIWorkloads
// installing the same chart to different downstream clusters don't clobber each
// other in fleet-default (which uses (namespace, name) for bundle identity, the
// same as any K8s object). The cluster suffix is the Rancher cluster ID
// (`local`, `c-zh74k`, …), sanitized defensively into a DNS-1123 label.
export function buildBundleNameForCluster(release: string, namespace: string, clusterId: string): string {
  return capBundleName(`suse-ai-${ release }-${ namespace }-${ clusterId }`);
}

const HELM_HASH_LEN = 6;  // base36 suffix; 36^6 ≈ 2.2e9 distinct values, ample for collision avoidance.

export { capReleaseName };


interface ClientSecretRef { name: string; namespace: string; }

interface ClusterRepoAccess {
  clientSecret: ClientSecretRef | null;
  url: string;
}

// Read the endpoint and clientSecret ref from a Rancher ClusterRepo resource.
// Rancher stores spec.clientSecret as {name, namespace} for OCI repos,
// or as a plain string in older versions.
async function readClusterRepoAccess(store: any, repoName: string): Promise<ClusterRepoAccess | null> {
  try {
    const res = await store.dispatch('management/find', {
      type: 'catalog.cattle.io.clusterrepo',
      id:   repoName,
    });
    const cs = res?.spec?.clientSecret;
    let clientSecret: ClientSecretRef | null = null;
    if (typeof cs === 'object' && cs?.name) {
      clientSecret = { name: cs.name, namespace: cs.namespace || 'cattle-system' };
    } else if (typeof cs === 'string' && cs) {
      clientSecret = { name: cs, namespace: 'cattle-system' };
    }
    return {
      clientSecret,
      url: res?.spec?.url || res?.spec?.ociRepo || '',
    };
  } catch { return null; }
}

// ociChartRef builds the OCI chart reference a Fleet HelmOp pulls from. Mirror
// of the operator's ociChartRef (aiworkload/blueprint.go): Fleet treats
// helm.repo as the full chart path, so a namespace-style repo gets the chart
// name appended, while a single-chart repo whose URL already ends in the chart
// name is used as-is (appending would double the last segment and the pull
// would be denied).
export function ociChartRef(repoURL: string, chartName: string): string {
  const trimmed = repoURL.replace(/\/+$/, '');

  if (!chartName || trimmed.endsWith(`/${ chartName }`)) {
    return trimmed;
  }

  return `${ trimmed }/${ chartName }`;
}

export function registryHostFromRepoURL(repoURL: string): string {
  try {
    return new URL(repoURL).host;
  } catch {
    return '';
  }
}

// Read a kubernetes.io/basic-auth secret and return decoded credentials.
async function readAuthSecret(store: any, ref: ClientSecretRef): Promise<{ username: string; password: string } | null> {
  try {
    const res = await store.dispatch('rancher/request', {
      url:     `/k8s/clusters/local/api/v1/namespaces/${ref.namespace}/secrets/${ref.name}`,
      timeout: TIMEOUT_VALUES.CLUSTER,
    });
    const secretObj = res?.kind === 'Secret' ? res : (res?.data?.kind === 'Secret' ? res.data : res);
    const dataMap   = secretObj?.data || {};
    const decode    = (k: string): string | null => dataMap[k] ? atob(String(dataMap[k])) : null;
    const username  = decode('username');
    const password  = decode('password');
    return username && password ? { username, password } : null;
  } catch { return null; }
}

// buildFleetBundleYAML produces the Fleet HelmOp manifest as a YAML string (used by GitOps path).
export function buildFleetBundleYAML(params: {
  bundleName:       string;
  // release is the user-facing Helm release name (the value the user picks
  // in the wizard, defaulted to the chart name). Threaded separately from
  // bundleName so chart sub-resources templated as `{{ .Release.Name }}-foo`
  // don't blow past the K8s 63-char DNS-label limit when the bundle name is
  // long.
  release:          string;
  chartName:        string;
  chartVersion:     string;
  chartRepoUrl:     string;
  helmSecretName:   string | null;
  values:           Record<string, any>;
  pullSecretNames:  string[];
  targetClusterIds: string[];
  targetNamespace:  string;
  library?:         'suse-ai' | 'nvidia';
}): string {
  const targets = params.targetClusterIds.map(id =>
    id === 'local'
      ? { clusterName: 'local' }
      : { clusterSelector: { matchLabels: { 'management.cattle.io/cluster-name': id } } }
  );
  const isLocalOnly    = params.targetClusterIds.every(id => id === 'local');
  const fleetNamespace = isLocalOnly ? 'fleet-local' : 'fleet-default';

  const values = JSON.parse(JSON.stringify(params.values));
  const pullSecretNames = withCombinedPullSecret(params.pullSecretNames, params.library);
  if (pullSecretNames.length > 0 && params.library === 'suse-ai') {
    // Only suse-ai charts get the combined pull secret via the standard pod-spec
    // paths. NVIDIA charts are handled by injectNvidiaPullSecretRefs below, which
    // references the operator-delivered ngc-secret (not the combined secret) in
    // the vendor-specific value shapes those charts actually read. Custom repos
    // are not part of this operator-managed pull-secret machinery: their chart
    // pull auth comes from the ClusterRepo clientSecret (helmSecretName), and no
    // pod-spec imagePullSecrets are injected on their behalf.
    mergeImagePullSecrets(values, pullSecretNames);
  }
  disableNvidiaChartSecrets(values, params.library);
  injectNvidiaPullSecretRefs(values, params.library, params.chartName);
  adaptPullSecretShapeForChart(params.chartName, values);

  const isOCI = params.chartRepoUrl.startsWith('oci://');
  const spec: Record<string, any> = {
    // defaultNamespace (not namespace): targets the release namespace without
    // forcing every resource into it. Fleet's strict `namespace` field rejects
    // any cluster-scoped resource (ClusterRole, CRD, webhook), which breaks
    // operator/CRD-bearing charts.
    defaultNamespace: params.targetNamespace,
    helm: {
      ...(isOCI ? {} : { chart: params.chartName }),
      version:     params.chartVersion,
      repo:        isOCI ? ociChartRef(params.chartRepoUrl, params.chartName) : params.chartRepoUrl,
      // releaseName uses the user's `release` (not the Fleet bundleName) so
      // chart sub-resources templated as `{{ .Release.Name }}-foo` fit under
      // the 63-char DNS-label limit even when bundleName approaches its own
      // 63-char cap. Pre-decoupling, the longest sub-name in the
      // nvidia-blueprint-rag chart (`-etcd-headless`, 14 chars) tipped the
      // overall name over 63.
      releaseName: capReleaseName(params.release),
      values,
      // Disable Fleet's ${ } value templating: we resolve all values ourselves,
      // and upstream charts legitimately use ${ } (e.g. OTel ${env:MY_POD_IP}),
      // which Fleet would otherwise mis-parse as a template function.
      disablePreProcess: true,
      // takeOwnership lets this chart's Helm install adopt resources the
      // operator pre-delivered (ngc-secret, ngc-api, suse-ai-pull-combined).
      // Many NIM-family charts template their own ngc-secret, and without it
      // the install aborts with "invalid ownership metadata".
      takeOwnership: true,
    },
    targets,
  };
  if (params.helmSecretName) {
    spec.helmSecretName = params.helmSecretName;
  }

  return JSON.stringify({
    apiVersion: 'fleet.cattle.io/v1alpha1',
    kind:       'HelmOp',
    metadata:   { name: params.bundleName, namespace: fleetNamespace },
    spec,
  }, null, 2);
}

// ensureAppCollectionPullSecrets creates an AppCollection image-pull secret in
// the target namespace on each cluster and appends its name to pullSecretNames.
// Resolves credentials from the application-collection ClusterRepo.
// No-op when AppCollection credentials can't be resolved. Used for suse-ai
// charts so subchart images pulled from AppCollection authenticate.
export async function ensureAppCollectionPullSecrets(
  store: any, targetNamespace: string, clusterIds: string[], pullSecretNames: string[],
): Promise<void> {
  try {
    const access = await readClusterRepoAccess(store, APP_COLLECTION_REPO_NAME);
    const creds = access?.clientSecret ? await readAuthSecret(store, access.clientSecret) : null;
    if (!creds) return;
    const host = registryHostFromRepoURL(access?.url || '');
    if (!host) return;
    const slug = host.replace(/[^a-z0-9]/g, '-');
    for (const clusterId of clusterIds) {
      try {
        const name = await ensureRegistrySecretSimple(
          store, clusterId, targetNamespace, host, slug, creds.username, creds.password,
        );
        if (name && !pullSecretNames.includes(name)) pullSecretNames.push(name);
      } catch (e) {
        console.warn('[SUSE-AI] AppCollection pull-secret failed for cluster', clusterId, e);
      }
    }
  } catch (e) {
    console.warn('[SUSE-AI] AppCollection pull-secret resolution skipped:', e);
  }
}

// disableNvidiaChartSecrets flips the `create` flag on the conventional NVIDIA
// chart secret blocks so the chart skips templating its own ngc-secret /
// ngc-api. Otherwise, charts whose `imagePullSecret.password` /
// `ngcApiSecret.password` default to "" combined with takeOwnership:true on
// the workload HelmOp end up overwriting the operator-delivered Secret with
// an empty-password template, breaking image pulls with 403 from nvcr.io.
//
// Mutates `values` in place. Safe to call on any vendor; pass library to
// gate it to NVIDIA charts only.
export function disableNvidiaChartSecrets(values: Record<string, any>, library?: 'suse-ai' | 'nvidia'): void {
  if (library !== 'nvidia') return;
  for (const [key, fallbackName] of [
    ['imagePullSecret', OPERATOR_NVIDIA_PULL_SECRET],
    ['ngcApiSecret',    'ngc-api'],
  ] as const) {
    const existing = values[key];
    if (existing && typeof existing === 'object' && !Array.isArray(existing)) {
      existing.create = false;
      // Fill the name when absent, null, or an empty string; honor a non-empty
      // author name and leave any non-string value untouched. Mirrors the Go
      // copy's disableChartSecretCreation type switch exactly.
      const nm = existing.name;
      if (nm === undefined || nm === null || nm === '') {
        existing.name = fallbackName;
      }
    } else {
      values[key] = { create: false, name: fallbackName };
    }
  }
}

// k8s-nim-operator is the one NVIDIA chart that reads its operator pull secrets
// from operator.image.pullSecrets. KEEP IN SYNC with nimOperatorChartName (Go).
const NIM_OPERATOR_CHART_NAME = 'k8s-nim-operator';

// isPlainObject reports whether v is a non-null, non-array object — the only
// shape into which these helpers write. Anything else (string, number, array)
// is treated as deliberate author intent and left untouched.
function isPlainObject(v: any): v is Record<string, any> {
  return v !== null && typeof v === 'object' && !Array.isArray(v);
}

// injectNvidiaPullSecretRefs is the TS port of the operator's
// injectNvidiaPullSecretRefs (operator/internal/controller/aiworkload/blueprint.go).
// It writes OPERATOR_NVIDIA_PULL_SECRET into the three value paths NVIDIA
// charts use for pod image pulls, so team-repo NIM charts (which default to a
// hardcoded `nvcrimagepullsecret` that nothing creates) instead reference the
// operator-delivered secret. The operator applies this to Blueprint and
// FleetBundle workloads; this copy covers the UI-owned Helm and GitOps paths.
//
// KEEP IN SYNC with the Go copy — the merge rules below mirror it exactly:
//   - path absent or null    → create with [ngc-secret]
//   - ngc-secret already set  → leave unchanged (idempotent)
//   - path present w/ entries → prepend ngc-secret (preserve author entries)
//   - path present w/ unexpected shape → leave untouched (honor author intent)
//
// Mutates `values` in place. Safe to call on any vendor; pass library to gate
// it to NVIDIA charts only. Sets the scalar global.ngcImagePullSecretName but
// never forces the global.imagePullSecrets list shape (owned by the non-nvidia
// code).
// chartName is required: override-only values cannot identify the NIM shape.
export function injectNvidiaPullSecretRefs(values: Record<string, any>, library: 'suse-ai' | 'nvidia' | undefined, chartName: string): void {
  if (library !== 'nvidia') return;
  const name = OPERATOR_NVIDIA_PULL_SECRET;

  // Top-level k8s pod-spec shape: list of {name} objects. Treat an explicit
  // null the same as absent — mirrors the Go copy's `case nil`, which fires for
  // both a missing key and a JSON null.
  const top = values.imagePullSecrets;
  if (top === undefined || top === null) {
    values.imagePullSecrets = [{ name }];
  } else if (Array.isArray(top)) {
    if (!top.some((e: any) => isPlainObject(e) && e.name === name)) {
      values.imagePullSecrets = [{ name }, ...top];
    }
  }

  // NIM workload shape: image.pullSecrets is a flat string list.
  injectFlatPullSecretList(values, 'image', name);
  // k8s-nim-operator shape: operator.image.pullSecrets, flat string list.
  // Other NVIDIA charts (GPU Operator, Network Operator) read operator.image as
  // a scalar image name, so a created map would shadow it and render
  // "nvcr.io/nvidia/map[pullSecrets:[ngc-secret]]:<version>". Missing maps are
  // created only for k8s-nim-operator; an existing operator.image map is always
  // honoured. Mirrors the Go copy.
  injectNestedFlatPullSecretList(values, 'operator', 'image', name, chartName.split('/').pop() === NIM_OPERATOR_CHART_NAME);
  // Scalar name shape: a single string naming the pull secret, read by some
  // charts at the top level and by others under global.
  injectNgcImagePullSecretName(values, name);
}

// injectNgcImagePullSecretName sets the scalar pull-secret name at both the top
// level and under global, since charts read one or the other (see
// setScalarSecretName for the per-key rule). global is created when absent but
// left alone if present with a non-object shape.
function injectNgcImagePullSecretName(values: Record<string, any>, name: string): void {
  setScalarSecretName(values, name);

  const global = values.global;
  if (global === undefined || global === null) {
    values.global = { ngcImagePullSecretName: name };
  } else if (isPlainObject(global)) {
    setScalarSecretName(global, name);
  }
}

// setScalarSecretName sets map.ngcImagePullSecretName to `name` when the key is
// absent or an empty string (the chart default the injector cannot see), honors a
// non-empty string override, and leaves any non-string value untouched.
function setScalarSecretName(map: Record<string, any>, name: string): void {
  const existing = map.ngcImagePullSecretName;
  if (existing === undefined || existing === null || existing === '') {
    map.ngcImagePullSecretName = name;
  }
}

// injectFlatPullSecretList adds `name` to the flat string list at
// values[topKey].pullSecrets, creating the parent map if absent. If the parent
// exists but isn't a plain object, leaves it untouched (author intent).
function injectFlatPullSecretList(values: Record<string, any>, topKey: string, name: string): void {
  const topRaw = values[topKey];
  if (topRaw === undefined) {
    values[topKey] = { pullSecrets: [name] };
    return;
  }
  if (!isPlainObject(topRaw)) return;
  injectFlatIntoMap(topRaw, name);
}

// injectNestedFlatPullSecretList walks values[topKey][midKey].pullSecrets,
// creating intermediate plain-object maps as needed. If any intermediate value
// exists but isn't a plain object, leaves it untouched (author intent).
function injectNestedFlatPullSecretList(values: Record<string, any>, topKey: string, midKey: string, name: string, createMissing: boolean): void {
  const topRaw = values[topKey];
  if (topRaw === undefined) {
    if (createMissing) {
      values[topKey] = { [midKey]: { pullSecrets: [name] } };
    }
    return;
  }
  if (!isPlainObject(topRaw)) return;
  const midRaw = topRaw[midKey];
  if (midRaw === undefined) {
    if (createMissing) {
      topRaw[midKey] = { pullSecrets: [name] };
    }
    return;
  }
  if (!isPlainObject(midRaw)) return;
  injectFlatIntoMap(midRaw, name);
}

// injectFlatIntoMap prepends `name` to map.pullSecrets (a flat string list),
// creating it if absent and skipping if already present.
function injectFlatIntoMap(map: Record<string, any>, name: string): void {
  const list = map.pullSecrets;
  // Treat an explicit null the same as absent — mirrors the Go copy's `case nil`,
  // which fires for both a missing key and a JSON null.
  if (list === undefined || list === null) {
    map.pullSecrets = [name];
  } else if (Array.isArray(list)) {
    if (!list.includes(name)) {
      map.pullSecrets = [name, ...list];
    }
  }
}
