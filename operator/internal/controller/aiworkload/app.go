/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package aiworkload

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	aiplatformv1alpha1 "github.com/SUSE/aif-operator/api/v1alpha1"
	"github.com/SUSE/aif-operator/internal/infra/rancher"
	"github.com/SUSE/aif-operator/internal/naming"
)

// reconcileAppPullSecrets runs the vendor-specific secret injector for an
// App-sourced AIWorkload so the resulting secret names end up on
// w.Status.PullSecretDeliveries (per-namespace bucket). It does NOT
// create or patch any HelmOp: for the FleetBundle strategy ensureAppHelmOp
// does that (and runs the injector again on the HelmOp's values); a Helm
// release is installed by the UI.
//
// The flow is intentionally minimal: resolve the chart's ClusterRepo,
// hand control to the matching injector, and merge whatever secret
// names it persisted into Status. The existing post-reconcile block in
// aiworkload_controller.go then takes over: deliverPullSecrets ships
// the secrets to local + each downstream cluster (one consolidated
// Bundle per cluster, with an SA-merge Job), and reconcilePullSecrets
// merges the names into every ServiceAccount on the local cluster.
//
// Pod-spec values injection (e.g. nvidia chart values.imagePullSecrets)
// happens inside the injector via the vals map argument. We pass an
// empty map and discard the mutated result here: the FleetBundle HelmOp
// gets its values from ensureAppHelmOp, and the values of a Helm release
// installed by the UI are not the operator's to change. The SA-merge Job covers
// the case where a chart-created pod doesn't reference
// imagePullSecrets explicitly: the kubelet pulls from the SA's
// defaulted list instead.
func (r *AIWorkloadReconciler) reconcileAppPullSecrets(
	ctx context.Context,
	w *aiplatformv1alpha1.AIWorkload,
) error {
	src := w.Spec.Source.App
	if src == nil || w.Spec.TargetNamespace == "" {
		return nil
	}

	// Skip the ClusterRepo resolve + injector run once this namespace's secrets
	// are already recorded. The App/Helm readiness poll re-enters this path every
	// 30s, and re-injecting each time is wasted work: the recorded names are
	// re-materialised (with current credential content) and re-applied by
	// deliverPullSecrets on every reconcile, so a credential rotation still
	// propagates without re-running the injector here.
	for _, d := range w.Status.PullSecretDeliveries {
		if d.Namespace == w.Spec.TargetNamespace && len(d.Names) > 0 {
			return nil
		}
	}

	// Resolve the ClusterRepo for the chart so the suseInjector can
	// pick up the repo's own basic-auth credentials when assembling the
	// combined pull secret. The nvidiaInjector ignores repoInfo (it
	// reads NVIDIA Settings directly).
	//
	// Fail soft when the ClusterRepo is missing or the catalog.cattle.io
	// API is unavailable: pull-secret injection is an enhancement, not a
	// precondition, and the rest of the App reconcile (status mirroring,
	// finalizer, etc.) must keep running. Other resolve errors (network,
	// permission) propagate so we don't silently mask infrastructure
	// problems.
	repoInfo, err := r.resolveClusterRepo(ctx, src.ChartRepo)
	if err != nil {
		if stderrors.Is(err, rancher.ErrClusterRepoNotReady) || meta.IsNoMatchError(err) {
			log.FromContext(ctx).Info("App pull-secret injection skipped: ClusterRepo not available",
				"chartRepo", src.ChartRepo, "reason", err.Error())
			return nil
		}
		return fmt.Errorf("resolve ClusterRepo %q for App workload %s/%s: %w",
			src.ChartRepo, w.Namespace, w.Name, err)
	}

	// vals is intentionally discarded — see function comment.
	vals := map[string]any{}
	created, err := r.injectorForRepo(src.Vendor, repoInfo, src.ChartName).Apply(ctx, r.localCC(), w.Spec.TargetNamespace, repoInfo, vals, targetsLocalCluster(w))
	if err != nil {
		return fmt.Errorf("inject pull secrets for App workload %s/%s (vendor=%q): %w",
			w.Namespace, w.Name, src.Vendor, err)
	}
	w.Status.PullSecretDeliveries = mergePullSecretDelivery(w.Status.PullSecretDeliveries, w.Spec.TargetNamespace, created)
	return nil
}

// appComponent describes an App-sourced workload's chart as a Blueprint
// component, so the App HelmOp renders through the same code as a Blueprint
// component's (applyComponentHelmOp).
func appComponent(w *aiplatformv1alpha1.AIWorkload) aiplatformv1alpha1.BlueprintComponent {
	app := w.Spec.Source.App
	if app == nil {
		return aiplatformv1alpha1.BlueprintComponent{}
	}
	return aiplatformv1alpha1.BlueprintComponent{
		ChartRepo:    app.ChartRepo,
		ChartName:    app.ChartName,
		ChartVersion: app.ChartVersion,
		ReleaseName:  app.Release,
		Vendor:       app.Vendor,
	}
}

// appBundleName is the name of an App FleetBundle workload's HelmOp (and the
// Bundle Fleet generates from it): the name the UI recorded in
// spec.fleetBundleNames, or, when there is none, the name a Blueprint component
// with the same chart would get.
func appBundleName(w *aiplatformv1alpha1.AIWorkload) string {
	if len(w.Spec.FleetBundleNames) > 0 && w.Spec.FleetBundleNames[0] != "" {
		return w.Spec.FleetBundleNames[0]
	}
	chart := ""
	if w.Spec.Source.App != nil {
		chart = w.Spec.Source.App.ChartName
	}
	return blueprintBundleName(w.Name, chart)
}

// isAppFleetBundle reports whether the operator owns the workload's HelmOp as
// an App FleetBundle workload.
func isAppFleetBundle(w *aiplatformv1alpha1.AIWorkload) bool {
	return w.Spec.Source.SourceType == aiplatformv1alpha1.AIWorkloadSourceApp &&
		w.Spec.Source.App != nil &&
		w.Spec.DeployStrategy == aiplatformv1alpha1.AIWorkloadDeployFleetBundle
}

// fleetBundleNames returns the Fleet HelmOp/Bundle names a workload deploys
// through: appBundleName for App FleetBundle workloads, whose name may be
// derived rather than recorded, else spec.fleetBundleNames.
func fleetBundleNames(w *aiplatformv1alpha1.AIWorkload) []string {
	if isAppFleetBundle(w) {
		return []string{appBundleName(w)}
	}
	return w.Spec.FleetBundleNames
}

// ensureAppHelmOp creates or updates the Fleet HelmOp of an App workload with
// the FleetBundle strategy; for every other workload it does nothing. The
// HelmOp is rendered by applyComponentHelmOp with none of the Blueprint-only
// steps (no dependsOn, retry epoch, downgrade hold, floor or baselines).
//
// Only HTTP and OCI ClusterRepos are supported: a HelmOp cannot pull from a
// git-backed repo, and the built-in charts are Blueprint-only.
//
// An unlabelled HelmOp of the same name (one the browser created before the
// operator owned App HelmOps) is taken over in place; one labelled with another
// workload's UID is refused. See takeOverHelmOp.
func (r *AIWorkloadReconciler) ensureAppHelmOp(ctx context.Context, w *aiplatformv1alpha1.AIWorkload) error {
	if !isAppFleetBundle(w) {
		return nil
	}
	c := appComponent(w)
	repoInfo, err := r.resolveClusterRepo(ctx, c.ChartRepo)
	if err != nil {
		return fmt.Errorf("resolve repo %q for App workload %s/%s: %w", c.ChartRepo, w.Namespace, w.Name, err)
	}
	switch repoInfo.Kind {
	case repoKindGit:
		return fmt.Errorf("App workload %s/%s: ClusterRepo %q is git-backed; the FleetBundle strategy supports only HTTP and OCI repos",
			w.Namespace, w.Name, c.ChartRepo)
	case repoKindBuiltin:
		return fmt.Errorf("App workload %s/%s: repo %q holds the operator's built-in charts, which only Blueprints can deploy",
			w.Namespace, w.Name, c.ChartRepo)
	}
	_, err = r.applyComponentHelmOp(ctx, w, c, appBundleName(w), repoInfo, componentHelmOpOptions{
		BeforeApply: func(ctx context.Context, desired *unstructured.Unstructured) error {
			return r.takeOverHelmOp(ctx, w, desired)
		},
	})
	return err
}

// takeOverHelmOp makes an existing HelmOp named like desired, but carrying no
// workload label (the browser wrote it), match desired before it is
// server-side applied. It is taken over only when ownsOrMayAdoptHelmOp proves
// the browser wrote it for this workload; a HelmOp labelled with another
// workload's UID, or an unlabelled one without that proof, is refused with a
// helmOpOwnershipError.
//
// Server-side apply alone cannot do it: fields the browser set and the render
// no longer has (an old value key, spec.namespace) stay owned by the browser's
// field manager and would never be removed. So the takeover is two writes to
// the same object, never a delete (deleting a HelmOp makes Fleet uninstall the
// release):
//
//  1. a full Update replacing the spec with the rendered one and adding the
//     workload label. The spec written is the complete render, so Fleet never
//     sees a partial HelmOp.
//  2. a patch of metadata.managedFields handing every spec field to the
//     operator's apply manager (claimSpecFields). After the Update, the browser's
//     manager still co-owns the fields it set to the same value, and the
//     Update's own manager owns the rest; either would keep a field the render
//     later drops. Metadata ownership (finalizers, other labels) is left alone.
//
// The server-side apply that follows is then the only owner of the spec.
func (r *AIWorkloadReconciler) takeOverHelmOp(ctx context.Context, w *aiplatformv1alpha1.AIWorkload, desired *unstructured.Unstructured) error {
	existing := &unstructured.Unstructured{}
	existing.SetGroupVersionKind(helmOpGVK)
	key := types.NamespacedName{Namespace: desired.GetNamespace(), Name: desired.GetName()}
	if err := r.Get(ctx, key, existing); err != nil {
		if errors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get HelmOp %s: %w", key, err)
	}
	if existing.GetLabels()[workloadUIDLabel] == string(w.UID) {
		return nil
	}
	// Labelled with another workload's UID, or unlabelled without proof that the
	// browser wrote it for this workload: spec.fleetBundleNames is user input,
	// so the name alone could point at anyone's HelmOp.
	if ok, why := ownsOrMayAdoptHelmOp(w, existing, helmChartSourceOf(desired)); !ok {
		return &helmOpOwnershipError{msg: fmt.Sprintf("refusing to take over HelmOp %s for workload %s/%s (%s): %s",
			key, w.Namespace, w.Name, w.UID, why)}
	}
	spec, found, err := unstructured.NestedFieldNoCopy(desired.Object, "spec")
	if err != nil || !found || spec == nil {
		return fmt.Errorf("take over HelmOp %s: the rendered HelmOp has no spec", key)
	}
	labels := existing.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels[workloadUIDLabel] = string(w.UID)
	existing.SetLabels(labels)
	existing.Object["spec"] = spec
	if err := r.Update(ctx, existing, client.FieldOwner(operatorFieldManager)); err != nil {
		return fmt.Errorf("take over HelmOp %s: %w", key, err)
	}
	log.FromContext(ctx).Info("Took over HelmOp created outside the operator", "namespace", key.Namespace, "name", key.Name)

	claimed, changed, err := claimSpecFields(existing.GetManagedFields(), operatorFieldManager, existing.GetAPIVersion())
	if err != nil {
		return fmt.Errorf("take over HelmOp %s field ownership: %w", key, err)
	}
	if !changed {
		return nil
	}
	patch, err := json.Marshal([]map[string]any{
		{"op": "replace", "path": "/metadata/managedFields", "value": claimed},
		// Fails the patch with a conflict if the HelmOp changed since the Update.
		{"op": "replace", "path": "/metadata/resourceVersion", "value": existing.GetResourceVersion()},
	})
	if err != nil {
		return err
	}
	if err := r.Patch(ctx, existing, client.RawPatch(types.JSONPatchType, patch)); err != nil {
		return fmt.Errorf("take over HelmOp %s field ownership: %w", key, err)
	}
	return nil
}

// operatorFieldManager is the field manager the operator server-side applies
// its Fleet objects with.
const operatorFieldManager = "aif-operator"

// claimSpecFields moves ownership of every spec field from the other managers
// of the main resource to applyManager's Apply entry, creating that entry if
// needed. Entries left owning nothing are dropped; subresource entries (status)
// are untouched. changed reports whether anything moved.
func claimSpecFields(entries []metav1.ManagedFieldsEntry, applyManager, apiVersion string) ([]metav1.ManagedFieldsEntry, bool, error) {
	claimed := map[string]any{}
	out := make([]metav1.ManagedFieldsEntry, 0, len(entries)+1)
	applyIdx := -1
	for _, e := range entries {
		if e.Subresource != "" || e.FieldsV1 == nil {
			out = append(out, e)
			continue
		}
		if e.Manager == applyManager && e.Operation == metav1.ManagedFieldsOperationApply {
			applyIdx = len(out)
			out = append(out, e)
			continue
		}
		fields := map[string]any{}
		if err := json.Unmarshal(e.FieldsV1.Raw, &fields); err != nil {
			return nil, false, fmt.Errorf("decode managedFields of %q: %w", e.Manager, err)
		}
		spec, ok := fields["f:spec"].(map[string]any)
		if !ok {
			out = append(out, e)
			continue
		}
		mergeFieldSets(claimed, spec)
		delete(fields, "f:spec")
		if len(fields) == 0 {
			continue
		}
		raw, err := json.Marshal(fields)
		if err != nil {
			return nil, false, err
		}
		e.FieldsV1 = &metav1.FieldsV1{Raw: raw}
		out = append(out, e)
	}
	if len(claimed) == 0 {
		return entries, false, nil
	}

	applyFields := map[string]any{}
	if applyIdx >= 0 {
		if err := json.Unmarshal(out[applyIdx].FieldsV1.Raw, &applyFields); err != nil {
			return nil, false, fmt.Errorf("decode managedFields of %q: %w", applyManager, err)
		}
	} else {
		out = append(out, metav1.ManagedFieldsEntry{
			Manager:    applyManager,
			Operation:  metav1.ManagedFieldsOperationApply,
			APIVersion: apiVersion,
			FieldsType: "FieldsV1",
		})
		applyIdx = len(out) - 1
	}
	spec, _ := applyFields["f:spec"].(map[string]any)
	if spec == nil {
		spec = map[string]any{}
	}
	mergeFieldSets(spec, claimed)
	applyFields["f:spec"] = spec
	raw, err := json.Marshal(applyFields)
	if err != nil {
		return nil, false, err
	}
	now := metav1.Now()
	out[applyIdx].FieldsV1 = &metav1.FieldsV1{Raw: raw}
	out[applyIdx].Time = &now
	return out, true, nil
}

// mergeFieldSets unions the FieldsV1 trie src into dst.
func mergeFieldSets(dst, src map[string]any) {
	for k, v := range src {
		sub, ok := v.(map[string]any)
		if !ok {
			dst[k] = v
			continue
		}
		d, ok := dst[k].(map[string]any)
		if !ok {
			d = map[string]any{}
			dst[k] = d
		}
		mergeFieldSets(d, sub)
	}
}

// reasonHelmOpOwnershipConflict and reasonHelmOpRenderFailed are the Ready
// reasons of an App FleetBundle workload whose HelmOp the operator could not
// create or update (see recordAppHelmOpResult).
const (
	reasonHelmOpOwnershipConflict = "HelmOpOwnershipConflict"
	reasonHelmOpRenderFailed      = "HelmOpRenderFailed"
)

// helmOpOwnershipError reports a HelmOp (or Bundle) the operator will not take
// over or delete for a workload because it is not provably the workload's.
type helmOpOwnershipError struct{ msg string }

func (e *helmOpOwnershipError) Error() string { return e.msg }

// recordAppHelmOpResult surfaces the outcome of ensureAppHelmOp on the
// workload: a failure sets Ready=False (HelmOpOwnershipConflict for a refused
// takeover, else HelmOpRenderFailed) with the truncated error, plus a Warning
// event when the reason or message is new; a success clears such a condition.
// The phase is left to the Fleet status mirror.
func (r *AIWorkloadReconciler) recordAppHelmOpResult(w *aiplatformv1alpha1.AIWorkload, err error) {
	cur := meta.FindStatusCondition(w.Status.Conditions, conditionTypeReady)
	if err == nil {
		if cur != nil && (cur.Reason == reasonHelmOpOwnershipConflict || cur.Reason == reasonHelmOpRenderFailed) {
			meta.RemoveStatusCondition(&w.Status.Conditions, conditionTypeReady)
		}
		return
	}
	reason := reasonHelmOpRenderFailed
	var conflict *helmOpOwnershipError
	if stderrors.As(err, &conflict) {
		reason = reasonHelmOpOwnershipConflict
	}
	message := truncateForCondition(err.Error())
	if cur == nil || cur.Reason != reason || cur.Message != message {
		r.event(w, corev1.EventTypeWarning, reason, "%s", message)
	}
	setCondition(&w.Status.Conditions, conditionTypeReady, metav1.ConditionFalse, reason, message, w.Generation)
}

// nonDNSLabelChars matches what the UI's capBundleName replaces with '-'.
var nonDNSLabelChars = regexp.MustCompile(`[^a-z0-9-]+`)

// uiBundleName is the UI's capBundleName applied to parts joined by '-'
// (ui/pkg/aif-ui/services/fleet-bundle.ts): lower-cased, every run of
// characters outside [a-z0-9-] replaced by '-', leading and trailing '-'
// trimmed, then capped at 63 characters with the FNV-1a/base36 suffix. It must
// stay byte-identical to the UI (TestUIBundleName_MatchesUIFunction).
func uiBundleName(parts ...string) string {
	safe := nonDNSLabelChars.ReplaceAllString(strings.ToLower(strings.Join(parts, "-")), "-")
	return naming.TruncateDNS1123Label(strings.Trim(safe, "-"), 63)
}

// browserBundleNames returns the HelmOp names the UI derives for an App
// workload: buildBundleNameForCluster for each target cluster, plus the older
// per-workload buildBundleName.
func browserBundleNames(w *aiplatformv1alpha1.AIWorkload) []string {
	app := w.Spec.Source.App
	if app == nil {
		return nil
	}
	names := []string{uiBundleName("suse-ai", app.Release, w.Spec.TargetNamespace)}
	for _, c := range w.Spec.TargetClusters {
		names = append(names, uiBundleName("suse-ai", app.Release, w.Spec.TargetNamespace, c))
	}
	return names
}

// helmChartSource is the chart a HelmOp (or the Bundle Fleet generates from
// it) pulls: spec.helm.chart and spec.helm.repo. An OCI source has no chart.
type helmChartSource struct{ Chart, Repo string }

func helmChartSourceOf(obj *unstructured.Unstructured) helmChartSource {
	chart, _, _ := unstructured.NestedString(obj.Object, "spec", "helm", "chart")
	repo, _, _ := unstructured.NestedString(obj.Object, "spec", "helm", "repo")
	return helmChartSource{Chart: chart, Repo: strings.TrimSuffix(repo, "/")}
}

// appChartSource is the helmChartSource the operator renders for an App
// workload's chart (see setHelmChartSource), resolved from its ClusterRepo.
func (r *AIWorkloadReconciler) appChartSource(ctx context.Context, w *aiplatformv1alpha1.AIWorkload) (helmChartSource, error) {
	app := w.Spec.Source.App
	if app == nil {
		return helmChartSource{}, fmt.Errorf("workload %s/%s has no App source", w.Namespace, w.Name)
	}
	repoInfo, err := r.resolveClusterRepo(ctx, app.ChartRepo)
	if err != nil {
		return helmChartSource{}, err
	}
	helm := map[string]any{}
	setHelmChartSource(helm, repoInfo.URL, app.ChartName, strings.HasPrefix(repoInfo.URL, "oci://"))
	chart, _ := helm["chart"].(string)
	repo, _ := helm["repo"].(string)
	return helmChartSource{Chart: chart, Repo: strings.TrimSuffix(repo, "/")}, nil
}

// ownsOrMayAdoptHelmOp reports whether obj, a HelmOp or Bundle named after
// one of w's Fleet bundle names, is w's to take over or delete, and why not
// otherwise. One labelled with w's UID is; one labelled with another UID is
// not. An unlabelled one is only if it is provably the HelmOp the browser
// created for w before the operator owned App HelmOps:
//
//   - w is an App FleetBundle workload and obj's name is one the UI derives
//     for its release, namespace and target clusters (browserBundleNames). A
//     derived name (no recorded fleetBundleNames) is always created labelled by
//     the operator, so it never needs adopting;
//   - obj deploys want, the chart and repo the operator renders for w;
//   - every target of obj is one of w's target clusters, in the shape the UI
//     wrote (see targetClusterID).
//
// spec.fleetBundleNames is user input, so without these checks a user could
// make the operator overwrite or delete any unlabelled HelmOp.
func ownsOrMayAdoptHelmOp(w *aiplatformv1alpha1.AIWorkload, obj *unstructured.Unstructured, want helmChartSource) (bool, string) {
	switch owner := obj.GetLabels()[workloadUIDLabel]; owner {
	case string(w.UID):
		return true, ""
	case "":
	default:
		return false, fmt.Sprintf("it is owned by workload %s", owner)
	}
	if !isAppFleetBundle(w) || len(w.Spec.FleetBundleNames) == 0 ||
		w.Spec.FleetBundleNames[0] != obj.GetName() || !slices.Contains(browserBundleNames(w), obj.GetName()) {
		return false, fmt.Sprintf("it has no owner label and its name is not one the AIF UI derives for release %q in namespace %q on clusters %v",
			releaseOf(w), w.Spec.TargetNamespace, w.Spec.TargetClusters)
	}
	return appHelmOpMatches(w, obj, want)
}

// appHelmOpMatches reports whether obj, a HelmOp or Bundle without an owner
// label, deploys want (the chart and repo the operator renders for App
// workload w) and targets only w's clusters, in the shape the UI writes, and
// why not otherwise. ownsOrMayAdoptHelmOp and appGitOpsMayClaimUnlabelled
// share it; the target check is the real guard (creating w requires owning
// every cluster in w.Spec.TargetClusters).
func appHelmOpMatches(w *aiplatformv1alpha1.AIWorkload, obj *unstructured.Unstructured, want helmChartSource) (bool, string) {
	if got := helmChartSourceOf(obj); got != want {
		return false, fmt.Sprintf("it has no owner label and deploys chart %q from %q, not this workload's chart %q from %q",
			got.Chart, got.Repo, want.Chart, want.Repo)
	}
	targets, _, _ := unstructured.NestedSlice(obj.Object, "spec", "targets")
	if len(targets) == 0 {
		return false, "it has no owner label and names no target clusters"
	}
	for _, t := range targets {
		id, ok := targetClusterID(obj.GetNamespace(), t)
		if !ok {
			return false, fmt.Sprintf("it has no owner label and its target %v does not name a single cluster", t)
		}
		if !slices.Contains(w.Spec.TargetClusters, id) {
			return false, fmt.Sprintf("it has no owner label and targets cluster %q, which this workload does not", id)
		}
	}
	return true, ""
}

func releaseOf(w *aiplatformv1alpha1.AIWorkload) string {
	if w.Spec.Source.App == nil {
		return ""
	}
	return w.Spec.Source.App.Release
}

// targetClusterID returns the Rancher cluster a Fleet target in namespace ns
// selects, in the two shapes the UI and splitWorkloadTargets write:
// {clusterName: local} in fleet-local, and a clusterSelector matching only the
// management.cattle.io/cluster-name label. Any other shape (cluster groups,
// other selectors) may select clusters the workload does not target.
func targetClusterID(ns string, target any) (string, bool) {
	m, ok := target.(map[string]any)
	if !ok {
		return "", false
	}
	for k := range m {
		if k != "name" && k != "clusterName" && k != "clusterSelector" {
			return "", false
		}
	}
	_, hasName := m["clusterName"]
	_, hasSel := m["clusterSelector"]
	switch {
	case hasName && !hasSel:
		if name, _ := m["clusterName"].(string); name == "local" && ns == "fleet-local" {
			return "local", true
		}
	case hasSel && !hasName:
		sel, _ := m["clusterSelector"].(map[string]any)
		if len(sel) != 1 {
			return "", false
		}
		labels, _ := sel["matchLabels"].(map[string]any)
		if len(labels) != 1 {
			return "", false
		}
		if id, _ := labels["management.cattle.io/cluster-name"].(string); id != "" {
			return id, true
		}
	}
	return "", false
}
