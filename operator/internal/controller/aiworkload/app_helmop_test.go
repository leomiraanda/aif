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
	stderrors "errors"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apixv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	aiplatformv1alpha1 "github.com/SUSE/aif-operator/api/v1alpha1"
)

const (
	appTestOpNS     = "suse-ai-operator"
	appTestTargetNS = "ollama-ns"
	appTestRepo     = "app-oci"
	appTestRepoURL  = "oci://registry.example.com/charts"
	appTestAuth     = "app-oci-auth"
	appTestChart    = "ollama"
	appTestRelease  = "my-ollama"
	appTestDownID   = "c-m-abc123"
	// appTestBrowserName and appTestLegacyName are the HelmOp names the UI's
	// buildBundleNameForCluster(appTestRelease, appTestTargetNS, appTestDownID)
	// and buildBundleName(appTestRelease, appTestTargetNS) return.
	appTestBrowserName = "suse-ai-my-ollama-ollama-ns-c-m-abc123"
	appTestLegacyName  = "suse-ai-my-ollama-ollama-ns"
)

// downstreamTarget is the Fleet target the UI and the operator write for a
// downstream Rancher cluster.
func downstreamTarget(id string) map[string]any {
	return map[string]any{"clusterSelector": map[string]any{
		"matchLabels": map[string]any{"management.cattle.io/cluster-name": id},
	}}
}

// newAppHelmOpFixture builds a fake client holding an OCI ClusterRepo with a
// clientSecret (and the secret itself), operator Settings, and extra objects.
func newAppHelmOpFixture(t *testing.T, settings *aiplatformv1alpha1.Settings, extra ...client.Object) (client.Client, *AIWorkloadReconciler) {
	t.Helper()
	scheme := kruntime.NewScheme()
	if err := aiplatformv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add aiplatform scheme: %v", err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add core scheme: %v", err)
	}
	for _, gvk := range []schema.GroupVersionKind{helmOpGVK, bundleGVK, bundleDeploymentGVK, fleetClusterGVK} {
		scheme.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
		list := gvk
		list.Kind += "List"
		scheme.AddKnownTypeWithName(list, &unstructured.UnstructuredList{})
	}
	scheme.AddKnownTypeWithName(clusterRepoGVK, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(schema.GroupVersionKind{
		Group: "catalog.cattle.io", Version: "v1", Kind: "ClusterRepoList",
	}, &unstructured.UnstructuredList{})

	repo := &unstructured.Unstructured{}
	repo.SetGroupVersionKind(clusterRepoGVK)
	repo.SetName(appTestRepo)
	_ = unstructured.SetNestedField(repo.Object, appTestRepoURL, "spec", "url")
	_ = unstructured.SetNestedField(repo.Object, appTestAuth, "spec", "clientSecret", "name")
	_ = unstructured.SetNestedField(repo.Object, "cattle-system", "spec", "clientSecret", "namespace")

	auth := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: appTestAuth, Namespace: "cattle-system"},
		Type:       corev1.SecretTypeBasicAuth,
		Data:       map[string][]byte{"username": []byte("u"), "password": []byte("p")},
	}

	if settings == nil {
		settings = &aiplatformv1alpha1.Settings{
			ObjectMeta: metav1.ObjectMeta{Name: operatorSettingsName, Namespace: appTestOpNS},
		}
	}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(repo, auth, settings).
		WithObjects(extra...).
		WithReturnManagedFields().
		Build()
	return c, &AIWorkloadReconciler{Client: c, Scheme: scheme, OperatorNamespace: appTestOpNS}
}

// appHelmOpWorkload returns an App/FleetBundle AIWorkload whose componentValues
// set replicas: 2 for the chart.
func appHelmOpWorkload(targets, bundleNames []string) *aiplatformv1alpha1.AIWorkload {
	return &aiplatformv1alpha1.AIWorkload{
		ObjectMeta: metav1.ObjectMeta{Name: "my-app", Namespace: "default", UID: types.UID("uid-my-app")},
		Spec: aiplatformv1alpha1.AIWorkloadSpec{
			DisplayName:      "my-app",
			TargetNamespace:  appTestTargetNS,
			TargetClusters:   targets,
			DeployStrategy:   aiplatformv1alpha1.AIWorkloadDeployFleetBundle,
			FleetBundleNames: bundleNames,
			Source: aiplatformv1alpha1.AIWorkloadSource{
				SourceType: aiplatformv1alpha1.AIWorkloadSourceApp,
				App: &aiplatformv1alpha1.AppSource{
					ChartRepo:    appTestRepo,
					ChartName:    appTestChart,
					ChartVersion: "1.2.3",
					Release:      appTestRelease,
					Vendor:       aiplatformv1alpha1.ComponentVendorSUSE,
				},
			},
			ComponentValues: []aiplatformv1alpha1.ComponentValueOverride{{
				ComponentName: appTestChart,
				Values:        &apixv1.JSON{Raw: []byte(`{"replicas":2}`)},
			}},
		},
	}
}

func getAppHelmOp(t *testing.T, c client.Client, ns, name string) *unstructured.Unstructured {
	t.Helper()
	ho := &unstructured.Unstructured{}
	ho.SetGroupVersionKind(helmOpGVK)
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, ho); err != nil {
		t.Fatalf("HelmOp %s/%s not found: %v", ns, name, err)
	}
	return ho
}

// assertNoBlueprintOnlyOptions checks the App HelmOp carries none of the
// Blueprint-only render steps and that no render baseline was recorded.
func assertNoBlueprintOnlyOptions(t *testing.T, w *aiplatformv1alpha1.AIWorkload, ho *unstructured.Unstructured) {
	t.Helper()
	if _, found, _ := unstructured.NestedFieldNoCopy(ho.Object, "spec", "dependsOn"); found {
		t.Errorf("App HelmOp must not set spec.dependsOn")
	}
	if _, found, _ := unstructured.NestedFieldNoCopy(ho.Object, "spec", "forceSyncGeneration"); found {
		t.Errorf("App HelmOp must not set spec.forceSyncGeneration")
	}
	if paused, _, _ := unstructured.NestedBool(ho.Object, "spec", "paused"); paused {
		t.Errorf("App HelmOp must not be paused")
	}
	if len(w.Status.RenderBaselines) != 0 {
		t.Errorf("App HelmOp must not record render baselines, got %#v", w.Status.RenderBaselines)
	}
}

func helmOpReplicas(ho *unstructured.Unstructured) int64 {
	v, _, _ := unstructured.NestedFieldNoCopy(ho.Object, "spec", "helm", "values", "replicas")
	switch n := v.(type) {
	case int64:
		return n
	case float64:
		return int64(n)
	case int:
		return int64(n)
	}
	return -1
}

func TestAppHelmOp_DownstreamTargetCreatesHelmOpInFleetDefault(t *testing.T) {
	c, r := newAppHelmOpFixture(t, nil)
	w := appHelmOpWorkload([]string{appTestDownID}, []string{"my-app-bundle"})

	if err := r.ensureAppHelmOp(context.Background(), w); err != nil {
		t.Fatalf("ensureAppHelmOp: %v", err)
	}

	ho := getAppHelmOp(t, c, "fleet-default", "my-app-bundle")
	if got, _, _ := unstructured.NestedString(ho.Object, "spec", "helm", "repo"); got != appTestRepoURL+"/"+appTestChart {
		t.Errorf("spec.helm.repo: got %q want %q", got, appTestRepoURL+"/"+appTestChart)
	}
	if got, _, _ := unstructured.NestedString(ho.Object, "spec", "helm", "version"); got != "1.2.3" {
		t.Errorf("spec.helm.version: got %q want 1.2.3", got)
	}
	if got, _, _ := unstructured.NestedString(ho.Object, "spec", "helm", "releaseName"); got != appTestRelease {
		t.Errorf("spec.helm.releaseName: got %q want %q", got, appTestRelease)
	}
	if got := helmOpReplicas(ho); got != 2 {
		t.Errorf("spec.helm.values.replicas: got %d want 2", got)
	}
	if got, _, _ := unstructured.NestedString(ho.Object, "spec", "helmSecretName"); got != appTestAuth {
		t.Errorf("spec.helmSecretName: got %q want %q", got, appTestAuth)
	}
	if got, _, _ := unstructured.NestedString(ho.Object, "spec", "defaultNamespace"); got != appTestTargetNS {
		t.Errorf("spec.defaultNamespace: got %q want %q", got, appTestTargetNS)
	}
	targets, _, _ := unstructured.NestedSlice(ho.Object, "spec", "targets")
	if len(targets) != 1 {
		t.Fatalf("spec.targets: got %#v, want one entry", targets)
	}
	clusterName, _, _ := unstructured.NestedString(targets[0].(map[string]any),
		"clusterSelector", "matchLabels", "management.cattle.io/cluster-name")
	if clusterName != appTestDownID {
		t.Errorf("targets[0] cluster-name: got %q want %q", clusterName, appTestDownID)
	}
	if got := ho.GetLabels()[workloadUIDLabel]; got != string(w.UID) {
		t.Errorf("label %s: got %q want %q", workloadUIDLabel, got, w.UID)
	}
	assertNoBlueprintOnlyOptions(t, w, ho)

	// Downstream-only: nothing in fleet-local.
	other := &unstructured.Unstructured{}
	other.SetGroupVersionKind(helmOpGVK)
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "fleet-local", Name: "my-app-bundle"}, other); err == nil {
		t.Errorf("downstream-only workload must not create a fleet-local HelmOp")
	}
}

func TestAppHelmOp_LocalTargetUsesFleetLocal(t *testing.T) {
	c, r := newAppHelmOpFixture(t, nil)
	w := appHelmOpWorkload([]string{"local"}, []string{"my-app-bundle"})

	if err := r.ensureAppHelmOp(context.Background(), w); err != nil {
		t.Fatalf("ensureAppHelmOp: %v", err)
	}

	ho := getAppHelmOp(t, c, "fleet-local", "my-app-bundle")
	targets, _, _ := unstructured.NestedSlice(ho.Object, "spec", "targets")
	if len(targets) != 1 || targets[0].(map[string]any)["clusterName"] != "local" {
		t.Errorf("spec.targets: got %#v, want [{clusterName: local}]", targets)
	}
	assertNoBlueprintOnlyOptions(t, w, ho)
}

func TestAppHelmOp_NoBundleNameDerivesOne(t *testing.T) {
	c, r := newAppHelmOpFixture(t, nil)
	w := appHelmOpWorkload([]string{appTestDownID}, nil)

	want := blueprintBundleName(w.Name, appTestChart)
	if got := appBundleName(w); got != want {
		t.Errorf("appBundleName: got %q want %q", got, want)
	}
	if err := r.ensureAppHelmOp(context.Background(), w); err != nil {
		t.Fatalf("ensureAppHelmOp: %v", err)
	}
	getAppHelmOp(t, c, "fleet-default", want)

	w.Spec.FleetBundleNames = []string{"explicit"}
	if got := appBundleName(w); got != "explicit" {
		t.Errorf("appBundleName with fleetBundleNames: got %q want explicit", got)
	}
}

func TestAppHelmOp_TakesOverBrowserCreatedHelmOp(t *testing.T) {
	c, r := newAppHelmOpFixture(t, nil)
	w := appHelmOpWorkload([]string{appTestDownID}, []string{appTestBrowserName})

	// The browser's HelmOp: created through the API by another field manager
	// (so it owns its fields, as on a real cluster), without the workload label,
	// with a value the render does not have and one it shares (replicas: 2).
	existing := &unstructured.Unstructured{}
	existing.SetGroupVersionKind(helmOpGVK)
	existing.SetName(appTestBrowserName)
	existing.SetNamespace("fleet-default")
	existing.SetUID(types.UID("browser-helmop-uid")) // the fake client assigns none
	existing.SetLabels(map[string]string{"created-by": "ui"})
	_ = unstructured.SetNestedMap(existing.Object, map[string]any{
		"repo":    appTestRepoURL + "/" + appTestChart,
		"version": "1.0.0",
		"values":  map[string]any{"staleKey": "x", "replicas": int64(2)},
	}, "spec", "helm")
	_ = unstructured.SetNestedField(existing.Object, "browser-ns", "spec", "namespace")
	_ = unstructured.SetNestedSlice(existing.Object, []any{downstreamTarget(appTestDownID)}, "spec", "targets")
	if err := c.Create(context.Background(), existing, client.FieldOwner("rancher-ui")); err != nil {
		t.Fatalf("create browser HelmOp: %v", err)
	}
	browserUID := existing.GetUID()

	if err := r.ensureAppHelmOp(context.Background(), w); err != nil {
		t.Fatalf("ensureAppHelmOp: %v", err)
	}

	ho := getAppHelmOp(t, c, "fleet-default", appTestBrowserName)
	if ho.GetUID() != browserUID {
		t.Errorf("UID: got %q, want the browser HelmOp kept (%q)", ho.GetUID(), browserUID)
	}
	if got := ho.GetLabels()[workloadUIDLabel]; got != string(w.UID) {
		t.Errorf("label %s: got %q want %q", workloadUIDLabel, got, w.UID)
	}
	if _, found, _ := unstructured.NestedFieldNoCopy(ho.Object, "spec", "helm", "values", "staleKey"); found {
		t.Errorf("spec.helm.values.staleKey must be gone after takeover")
	}
	if _, found, _ := unstructured.NestedFieldNoCopy(ho.Object, "spec", "namespace"); found {
		t.Errorf("spec.namespace from the browser HelmOp must be gone after takeover")
	}
	if got := helmOpReplicas(ho); got != 2 {
		t.Errorf("spec.helm.values.replicas: got %d want 2", got)
	}
	if got, _, _ := unstructured.NestedString(ho.Object, "spec", "helm", "version"); got != "1.2.3" {
		t.Errorf("spec.helm.version: got %q want 1.2.3", got)
	}
	assertNoBlueprintOnlyOptions(t, w, ho)

	// A second reconcile is a plain apply on an owned HelmOp: still the same object.
	if err := r.ensureAppHelmOp(context.Background(), w); err != nil {
		t.Fatalf("second ensureAppHelmOp: %v", err)
	}
	if again := getAppHelmOp(t, c, "fleet-default", appTestBrowserName); again.GetUID() != browserUID {
		t.Errorf("UID after second reconcile: got %q", again.GetUID())
	}

	if got := ho.GetLabels()["created-by"]; got != "ui" {
		t.Errorf("labels set outside the operator must survive the takeover, got created-by=%q", got)
	}

	// The apply must be the only owner of the spec after the takeover: a value
	// the browser also set and the user later drops is removed from the HelmOp.
	w.Spec.ComponentValues = nil
	if err := r.ensureAppHelmOp(context.Background(), w); err != nil {
		t.Fatalf("third ensureAppHelmOp: %v", err)
	}
	dropped := getAppHelmOp(t, c, "fleet-default", appTestBrowserName)
	if _, found, _ := unstructured.NestedFieldNoCopy(dropped.Object, "spec", "helm", "values", "replicas"); found {
		t.Errorf("spec.helm.values.replicas must be removed once the workload drops it")
	}
}

func TestAppHelmOp_SpecChangeUpdatesHelmOp(t *testing.T) {
	c, r := newAppHelmOpFixture(t, nil)
	w := appHelmOpWorkload([]string{appTestDownID}, []string{"my-app-bundle"})

	if err := r.ensureAppHelmOp(context.Background(), w); err != nil {
		t.Fatalf("ensureAppHelmOp: %v", err)
	}
	w.Spec.Source.App.ChartVersion = "2.0.0"
	if err := r.ensureAppHelmOp(context.Background(), w); err != nil {
		t.Fatalf("second ensureAppHelmOp: %v", err)
	}

	ho := getAppHelmOp(t, c, "fleet-default", "my-app-bundle")
	if got, _, _ := unstructured.NestedString(ho.Object, "spec", "helm", "version"); got != "2.0.0" {
		t.Errorf("spec.helm.version: got %q want 2.0.0", got)
	}
	assertNoBlueprintOnlyOptions(t, w, ho)
}

func TestAppHelmOp_NvidiaVendorWiresNgcSecrets(t *testing.T) {
	userSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "ngc-user", Namespace: appTestOpNS},
		Data:       map[string][]byte{"username": []byte("$oauthtoken")},
	}
	tokenSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "ngc-token", Namespace: appTestOpNS},
		Data:       map[string][]byte{"token": []byte("nvapi-xyz")},
	}
	settings := &aiplatformv1alpha1.Settings{
		ObjectMeta: metav1.ObjectMeta{Name: operatorSettingsName, Namespace: appTestOpNS},
		Spec: aiplatformv1alpha1.SettingsSpec{
			Nvidia: aiplatformv1alpha1.NvidiaSettings{
				UserSecretRef:  &aiplatformv1alpha1.SecretKeyRef{Name: "ngc-user", Key: "username"},
				TokenSecretRef: &aiplatformv1alpha1.SecretKeyRef{Name: "ngc-token", Key: "token"},
			},
		},
	}
	c, r := newAppHelmOpFixture(t, settings, userSecret, tokenSecret)
	w := appHelmOpWorkload([]string{appTestDownID}, []string{"my-app-bundle"})
	w.Spec.Source.App.Vendor = aiplatformv1alpha1.ComponentVendorNvidia

	if err := r.ensureAppHelmOp(context.Background(), w); err != nil {
		t.Fatalf("ensureAppHelmOp: %v", err)
	}

	ho := getAppHelmOp(t, c, "fleet-default", "my-app-bundle")
	vals, _, _ := unstructured.NestedMap(ho.Object, "spec", "helm", "values")

	// Standard k8s pod-spec shape at top level.
	topList, ok := vals["imagePullSecrets"].([]any)
	if !ok || len(topList) != 1 {
		t.Fatalf("imagePullSecrets = %#v, want one entry", vals["imagePullSecrets"])
	}
	if entry, ok := topList[0].(map[string]any); !ok || entry["name"] != nvidiaImagePullSecretName {
		t.Errorf("imagePullSecrets[0] = %#v, want {name: %q}", topList[0], nvidiaImagePullSecretName)
	}
	// NIM flat-string shape.
	image, ok := vals["image"].(map[string]any)
	if !ok {
		t.Fatalf("image = %#v, want map", vals["image"])
	}
	if imgList, ok := image["pullSecrets"].([]any); !ok || len(imgList) != 1 || imgList[0] != nvidiaImagePullSecretName {
		t.Errorf("image.pullSecrets = %#v, want [%q]", image["pullSecrets"], nvidiaImagePullSecretName)
	}
	// Scalar global name, never the SUSE global.imagePullSecrets list.
	global, _ := vals["global"].(map[string]any)
	if _, ok := global["imagePullSecrets"]; ok {
		t.Errorf("nvidia App must not set global.imagePullSecrets, got %#v", global["imagePullSecrets"])
	}
	if got := global["ngcImagePullSecretName"]; got != nvidiaImagePullSecretName {
		t.Errorf("global.ngcImagePullSecretName = %#v, want %q", got, nvidiaImagePullSecretName)
	}
	// The user's own value survives the injection.
	if got := helmOpReplicas(ho); got != 2 {
		t.Errorf("spec.helm.values.replicas: got %d want 2", got)
	}
	assertNoBlueprintOnlyOptions(t, w, ho)
}

func TestAppHelmOp_RefusesGitBackedRepo(t *testing.T) {
	gitRepo := &unstructured.Unstructured{}
	gitRepo.SetGroupVersionKind(clusterRepoGVK)
	gitRepo.SetName("git-charts")
	_ = unstructured.SetNestedField(gitRepo.Object, "https://git.example.com/charts.git", "spec", "gitRepo")
	_ = unstructured.SetNestedField(gitRepo.Object, "main", "spec", "gitBranch")

	c, r := newAppHelmOpFixture(t, nil, gitRepo)
	w := appHelmOpWorkload([]string{appTestDownID}, []string{"my-app-bundle"})
	w.Spec.Source.App.ChartRepo = "git-charts"

	err := r.ensureAppHelmOp(context.Background(), w)
	if err == nil || !strings.Contains(err.Error(), "git-charts") {
		t.Fatalf("ensureAppHelmOp: got %v, want an error naming the git-backed repo", err)
	}
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(schema.GroupVersionKind{Group: "fleet.cattle.io", Version: "v1alpha1", Kind: "HelmOpList"})
	if err := c.List(context.Background(), list); err != nil {
		t.Fatalf("list HelmOps: %v", err)
	}
	if len(list.Items) != 0 {
		t.Errorf("git-backed App must create no HelmOp, got %d", len(list.Items))
	}
}

func TestAppHelmOp_OtherStrategiesUntouched(t *testing.T) {
	for _, strategy := range []aiplatformv1alpha1.AIWorkloadDeployStrategy{
		aiplatformv1alpha1.AIWorkloadDeployHelm,
		aiplatformv1alpha1.AIWorkloadDeployGitOps,
	} {
		t.Run(string(strategy), func(t *testing.T) {
			c, r := newAppHelmOpFixture(t, nil)
			w := appHelmOpWorkload([]string{appTestDownID}, []string{"my-app-bundle"})
			w.Spec.DeployStrategy = strategy

			if err := r.ensureAppHelmOp(context.Background(), w); err != nil {
				t.Fatalf("ensureAppHelmOp: %v", err)
			}
			list := &unstructured.UnstructuredList{}
			list.SetGroupVersionKind(schema.GroupVersionKind{Group: "fleet.cattle.io", Version: "v1alpha1", Kind: "HelmOpList"})
			if err := c.List(context.Background(), list); err != nil {
				t.Fatalf("list HelmOps: %v", err)
			}
			if len(list.Items) != 0 {
				t.Errorf("%s App workload must create no HelmOp, got %d", strategy, len(list.Items))
			}
		})
	}
}

func TestAppHelmOp_RefusesHelmOpOwnedByAnotherWorkload(t *testing.T) {
	c, r := newAppHelmOpFixture(t, nil)
	w := appHelmOpWorkload([]string{appTestDownID}, []string{"my-app-bundle"})

	// Another workload's HelmOp with the same name (colliding explicit or
	// derived names): it must not be overwritten.
	foreign := &unstructured.Unstructured{}
	foreign.SetGroupVersionKind(helmOpGVK)
	foreign.SetName("my-app-bundle")
	foreign.SetNamespace("fleet-default")
	foreign.SetLabels(map[string]string{workloadUIDLabel: "uid-other-workload"})
	_ = unstructured.SetNestedMap(foreign.Object, map[string]any{
		"version": "9.9.9",
		"values":  map[string]any{"otherKey": "keep"},
	}, "spec", "helm")
	if err := c.Create(context.Background(), foreign, client.FieldOwner("aif-operator")); err != nil {
		t.Fatalf("create foreign HelmOp: %v", err)
	}

	err := r.ensureAppHelmOp(context.Background(), w)
	if err == nil || !strings.Contains(err.Error(), "uid-other-workload") {
		t.Fatalf("ensureAppHelmOp: got %v, want an error naming the owning workload UID", err)
	}

	ho := getAppHelmOp(t, c, "fleet-default", "my-app-bundle")
	if got := ho.GetLabels()[workloadUIDLabel]; got != "uid-other-workload" {
		t.Errorf("label %s: got %q, want the other workload's UID kept", workloadUIDLabel, got)
	}
	if got, _, _ := unstructured.NestedString(ho.Object, "spec", "helm", "version"); got != "9.9.9" {
		t.Errorf("spec.helm.version: got %q, want the other workload's 9.9.9 kept", got)
	}
	if got, _, _ := unstructured.NestedString(ho.Object, "spec", "helm", "values", "otherKey"); got != "keep" {
		t.Errorf("spec.helm.values.otherKey: got %q, want keep", got)
	}
}

// derivedNameAppWorkload is an App/FleetBundle workload with no
// fleetBundleNames, so its HelmOp name is derived (appBundleName).
func derivedNameAppWorkload() *aiplatformv1alpha1.AIWorkload {
	return appHelmOpWorkload([]string{appTestDownID}, nil)
}

func derivedNameHelmOp(w *aiplatformv1alpha1.AIWorkload) *unstructured.Unstructured {
	ho := &unstructured.Unstructured{Object: map[string]any{}}
	ho.SetGroupVersionKind(helmOpGVK)
	ho.SetName(appBundleName(w))
	ho.SetNamespace("fleet-default")
	ho.SetLabels(map[string]string{workloadUIDLabel: string(w.UID)})
	return ho
}

func TestAppHelmOp_DerivedNameFleetStatus(t *testing.T) {
	w := derivedNameAppWorkload()
	name := appBundleName(w)
	// A BundleDeployment with no cluster-namespace label keeps the Fleet
	// cluster name as its ID (no Fleet Cluster lookup needed).
	bd := bundleDeploymentOn(name, "cluster-fleet-default-down", "down", "", name)
	cl := fakeClient(derivedNameHelmOp(w), bd)
	r := &AIWorkloadReconciler{Client: cl, Scheme: cl.Scheme()}

	if err := r.reconcileFleetStatus(context.Background(), w); err != nil {
		t.Fatalf("reconcileFleetStatus: %v", err)
	}
	if w.Status.Phase != aiplatformv1alpha1.AIWorkloadPhaseRunning {
		t.Errorf("phase: got %q, want Running (derived-name HelmOp and its BundleDeployment found)", w.Status.Phase)
	}
	if len(w.Status.ClusterStatuses) != 1 || w.Status.ClusterStatuses[0].ClusterID != "down" {
		t.Errorf("cluster statuses: got %+v, want one entry for down", w.Status.ClusterStatuses)
	}
}

func TestAppHelmOp_DerivedNameDeletionRemovesHelmOp(t *testing.T) {
	w := derivedNameAppWorkload()
	now := metav1.Now()
	w.DeletionTimestamp = &now
	w.Finalizers = []string{aiWorkloadFinalizer}
	name := appBundleName(w)

	bundle := &unstructured.Unstructured{Object: map[string]any{}}
	bundle.SetGroupVersionKind(bundleGVK)
	bundle.SetName(name)
	bundle.SetNamespace("fleet-default")

	cl := fakeClient(w, derivedNameHelmOp(w), bundle)
	r := &AIWorkloadReconciler{Client: cl, Scheme: cl.Scheme()}

	if _, err := r.handleDeletion(context.Background(), w); err != nil {
		t.Fatalf("handleDeletion: %v", err)
	}
	for _, gvk := range []schema.GroupVersionKind{helmOpGVK, bundleGVK} {
		got := &unstructured.Unstructured{}
		got.SetGroupVersionKind(gvk)
		err := cl.Get(context.Background(), types.NamespacedName{Namespace: "fleet-default", Name: name}, got)
		if !apierrors.IsNotFound(err) {
			t.Errorf("%s %s must be deleted with the workload, got err=%v", gvk.Kind, name, err)
		}
	}
}

func TestAppHelmOp_DerivedNameWatchMapsToWorkload(t *testing.T) {
	w := derivedNameAppWorkload()
	cl := fakeClient(w)
	r := &AIWorkloadReconciler{Client: cl, Scheme: cl.Scheme()}

	reqs := r.workloadsWithFleetBundle(context.Background(), appBundleName(w))
	if len(reqs) != 1 || reqs[0].Name != w.Name || reqs[0].Namespace != w.Namespace {
		t.Fatalf("workloadsWithFleetBundle(%q): got %+v, want the workload", appBundleName(w), reqs)
	}
}

// TestUIBundleName_MatchesUIFunction pins uiBundleName to the UI's
// buildBundleNameForCluster / buildBundleName (ui/pkg/aif-ui/services/fleet-bundle.ts).
// The expected names were produced by running those TypeScript functions.
func TestUIBundleName_MatchesUIFunction(t *testing.T) {
	cases := []struct {
		release, namespace, cluster, want string
	}{
		{"my-ollama", "ollama-ns", "c-m-abc123", "suse-ai-my-ollama-ollama-ns-c-m-abc123"},
		{"my-ollama", "ollama-ns", "", "suse-ai-my-ollama-ollama-ns"},
		{"ollama", "suse-ai", "local", "suse-ai-ollama-suse-ai-local"},
		{"My_Release", "NS.Dots", "C-ZH74K", "suse-ai-my-release-ns-dots-c-zh74k"},
		{"a-very-long-release-name-for-testing", "a-long-target-namespace-system", "c-skg6s",
			"suse-ai-a-very-long-release-name-for-testing-a-long-targ-tfjrd9"},
		{"a-very-long-release-name-for-testing-the-legacy-form", "a-long-target-namespace-system", "",
			"suse-ai-a-very-long-release-name-for-testing-the-legacy-mpu299"},
		{"x", "y", "-z-", "suse-ai-x-y--z"},
	}
	for _, tc := range cases {
		parts := []string{"suse-ai", tc.release, tc.namespace}
		if tc.cluster != "" {
			parts = append(parts, tc.cluster)
		}
		if got := uiBundleName(parts...); got != tc.want {
			t.Errorf("uiBundleName(%q): got %q want %q", parts, got, tc.want)
		}
	}
}

// browserHelmOp is an unlabelled HelmOp as the browser created it for the test
// chart, targeting targets.
func browserHelmOp(ns, name string, targets ...any) *unstructured.Unstructured {
	ho := &unstructured.Unstructured{Object: map[string]any{}}
	ho.SetGroupVersionKind(helmOpGVK)
	ho.SetName(name)
	ho.SetNamespace(ns)
	_ = unstructured.SetNestedMap(ho.Object, map[string]any{
		"repo":    appTestRepoURL + "/" + appTestChart,
		"version": "1.0.0",
	}, "spec", "helm")
	if len(targets) > 0 {
		_ = unstructured.SetNestedSlice(ho.Object, targets, "spec", "targets")
	}
	return ho
}

func fleetBundle(ns, name string, labels map[string]string) *unstructured.Unstructured {
	b := &unstructured.Unstructured{Object: map[string]any{}}
	b.SetGroupVersionKind(bundleGVK)
	b.SetName(name)
	b.SetNamespace(ns)
	b.SetLabels(labels)
	return b
}

func TestAppHelmOp_TakesOverLegacyNamedHelmOp(t *testing.T) {
	c, r := newAppHelmOpFixture(t, nil, browserHelmOp("fleet-local", appTestLegacyName, map[string]any{"clusterName": "local"}))
	w := appHelmOpWorkload([]string{"local"}, []string{appTestLegacyName})

	if err := r.ensureAppHelmOp(context.Background(), w); err != nil {
		t.Fatalf("ensureAppHelmOp: %v", err)
	}
	ho := getAppHelmOp(t, c, "fleet-local", appTestLegacyName)
	if got := ho.GetLabels()[workloadUIDLabel]; got != string(w.UID) {
		t.Errorf("label %s: got %q want %q", workloadUIDLabel, got, w.UID)
	}
}

// TestAppHelmOp_RefusesUnprovenUnlabelledHelmOp: an unlabelled HelmOp is taken
// over only when its name is one the UI derives for the workload, it deploys the
// workload's chart from the workload's repo, and it targets only the workload's
// clusters. Anything else may be someone else's HelmOp and is left untouched.
func TestAppHelmOp_RefusesUnprovenUnlabelledHelmOp(t *testing.T) {
	cases := []struct {
		name        string
		bundleNames []string
		existing    func(w *aiplatformv1alpha1.AIWorkload) *unstructured.Unstructured
		wantInError string
	}{
		{
			name:        "name the UI does not derive",
			bundleNames: []string{"admin-helmop"},
			existing: func(*aiplatformv1alpha1.AIWorkload) *unstructured.Unstructured {
				return browserHelmOp("fleet-default", "admin-helmop", downstreamTarget(appTestDownID))
			},
			wantInError: "name",
		},
		{
			name:        "derived name (no recorded name)",
			bundleNames: nil,
			existing: func(w *aiplatformv1alpha1.AIWorkload) *unstructured.Unstructured {
				return browserHelmOp("fleet-default", appBundleName(w), downstreamTarget(appTestDownID))
			},
			wantInError: "name",
		},
		{
			name:        "different chart repo",
			bundleNames: []string{appTestBrowserName},
			existing: func(*aiplatformv1alpha1.AIWorkload) *unstructured.Unstructured {
				ho := browserHelmOp("fleet-default", appTestBrowserName, downstreamTarget(appTestDownID))
				_ = unstructured.SetNestedField(ho.Object, "oci://other.example.com/charts/ollama", "spec", "helm", "repo")
				return ho
			},
			wantInError: "chart",
		},
		{
			name:        "different chart name",
			bundleNames: []string{appTestBrowserName},
			existing: func(*aiplatformv1alpha1.AIWorkload) *unstructured.Unstructured {
				ho := browserHelmOp("fleet-default", appTestBrowserName, downstreamTarget(appTestDownID))
				_ = unstructured.SetNestedField(ho.Object, "vllm", "spec", "helm", "chart")
				return ho
			},
			wantInError: "chart",
		},
		{
			name:        "targets another cluster",
			bundleNames: []string{appTestBrowserName},
			existing: func(*aiplatformv1alpha1.AIWorkload) *unstructured.Unstructured {
				return browserHelmOp("fleet-default", appTestBrowserName, downstreamTarget(appTestDownID), downstreamTarget("c-victim"))
			},
			wantInError: "c-victim",
		},
		{
			name:        "targets a cluster group",
			bundleNames: []string{appTestBrowserName},
			existing: func(*aiplatformv1alpha1.AIWorkload) *unstructured.Unstructured {
				return browserHelmOp("fleet-default", appTestBrowserName, map[string]any{"clusterGroup": "default"})
			},
			wantInError: "target",
		},
		{
			name:        "no targets",
			bundleNames: []string{appTestBrowserName},
			existing: func(*aiplatformv1alpha1.AIWorkload) *unstructured.Unstructured {
				return browserHelmOp("fleet-default", appTestBrowserName)
			},
			wantInError: "target",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := appHelmOpWorkload([]string{appTestDownID}, tc.bundleNames)
			existing := tc.existing(w)
			c, r := newAppHelmOpFixture(t, nil, existing)

			err := r.ensureAppHelmOp(context.Background(), w)
			var conflict *helmOpOwnershipError
			if !stderrors.As(err, &conflict) {
				t.Fatalf("ensureAppHelmOp: got %v, want a helmOpOwnershipError", err)
			}
			if !strings.Contains(err.Error(), tc.wantInError) {
				t.Errorf("error %q should mention %q", err, tc.wantInError)
			}
			ho := getAppHelmOp(t, c, existing.GetNamespace(), existing.GetName())
			if got := ho.GetLabels()[workloadUIDLabel]; got != "" {
				t.Errorf("label %s: got %q, want none (not taken over)", workloadUIDLabel, got)
			}
			if got, _, _ := unstructured.NestedString(ho.Object, "spec", "helm", "version"); got != "1.0.0" {
				t.Errorf("spec.helm.version: got %q, want the original 1.0.0", got)
			}
		})
	}
}

// deletingAppWorkload is appHelmOpWorkload marked for deletion with the finalizer.
func deletingAppWorkload(targets, bundleNames []string) *aiplatformv1alpha1.AIWorkload {
	w := appHelmOpWorkload(targets, bundleNames)
	now := metav1.Now()
	w.DeletionTimestamp = &now
	w.Finalizers = []string{aiWorkloadFinalizer}
	return w
}

func assertFleetObject(t *testing.T, c client.Client, gvk schema.GroupVersionKind, ns, name string, wantExists bool) {
	t.Helper()
	got := &unstructured.Unstructured{}
	got.SetGroupVersionKind(gvk)
	err := c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, got)
	switch {
	case wantExists && err != nil:
		t.Errorf("%s %s/%s must be kept, got err=%v", gvk.Kind, ns, name, err)
	case !wantExists && !apierrors.IsNotFound(err):
		t.Errorf("%s %s/%s must be deleted, got err=%v", gvk.Kind, ns, name, err)
	}
}

// TestAppHelmOp_DeletionKeepsForeignFleetObjects: deleting a workload that names
// another workload's HelmOp (in either Fleet workspace) must not delete it or
// its Bundle, which would uninstall that workload's release.
func TestAppHelmOp_DeletionKeepsForeignFleetObjects(t *testing.T) {
	w := deletingAppWorkload([]string{appTestDownID}, []string{"victim-bundle"})
	foreign := map[string]string{workloadUIDLabel: "uid-victim"}
	var objs []client.Object
	for _, ns := range fleetNamespaces {
		ho := browserHelmOp(ns, "victim-bundle", downstreamTarget(appTestDownID))
		ho.SetLabels(foreign)
		objs = append(objs, ho, fleetBundle(ns, "victim-bundle", foreign))
	}
	c, r := newAppHelmOpFixture(t, nil, append(objs, w)...)

	if _, err := r.handleDeletion(context.Background(), w); err != nil {
		t.Fatalf("handleDeletion: %v", err)
	}
	for _, ns := range fleetNamespaces {
		assertFleetObject(t, c, helmOpGVK, ns, "victim-bundle", true)
		assertFleetObject(t, c, bundleGVK, ns, "victim-bundle", true)
	}
}

// TestAppHelmOp_DeletionKeepsUnrelatedUnlabelledFleetObjects: an unlabelled
// HelmOp that fails the provenance check (here: another chart) is not deleted,
// nor is its Bundle.
func TestAppHelmOp_DeletionKeepsUnrelatedUnlabelledFleetObjects(t *testing.T) {
	for _, tc := range []struct {
		name, bundleName string
		mutate           func(*unstructured.Unstructured)
	}{
		{"name the UI does not derive", "admin-helmop", func(*unstructured.Unstructured) {}},
		{"different chart", appTestBrowserName, func(ho *unstructured.Unstructured) {
			_ = unstructured.SetNestedField(ho.Object, "oci://other.example.com/charts/ollama", "spec", "helm", "repo")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := deletingAppWorkload([]string{appTestDownID}, []string{tc.bundleName})
			ho := browserHelmOp("fleet-default", tc.bundleName, downstreamTarget(appTestDownID))
			tc.mutate(ho)
			c, r := newAppHelmOpFixture(t, nil, ho, fleetBundle("fleet-default", tc.bundleName, nil), w)

			if _, err := r.handleDeletion(context.Background(), w); err != nil {
				t.Fatalf("handleDeletion: %v", err)
			}
			assertFleetObject(t, c, helmOpGVK, "fleet-default", tc.bundleName, true)
			assertFleetObject(t, c, bundleGVK, "fleet-default", tc.bundleName, true)
		})
	}
}

// TestAppHelmOp_DeletionRemovesUnlabelledBrowserHelmOp: a workload deleted
// before its first reconcile after the upgrade still removes the browser's
// HelmOp and Bundle when they provably belong to it.
func TestAppHelmOp_DeletionRemovesUnlabelledBrowserHelmOp(t *testing.T) {
	w := deletingAppWorkload([]string{appTestDownID}, []string{appTestBrowserName})
	c, r := newAppHelmOpFixture(t, nil,
		browserHelmOp("fleet-default", appTestBrowserName, downstreamTarget(appTestDownID)),
		fleetBundle("fleet-default", appTestBrowserName, nil), w)

	if _, err := r.handleDeletion(context.Background(), w); err != nil {
		t.Fatalf("handleDeletion: %v", err)
	}
	assertFleetObject(t, c, helmOpGVK, "fleet-default", appTestBrowserName, false)
	assertFleetObject(t, c, bundleGVK, "fleet-default", appTestBrowserName, false)
}

func readyCondition(w *aiplatformv1alpha1.AIWorkload) *metav1.Condition {
	return meta.FindStatusCondition(w.Status.Conditions, conditionTypeReady)
}

// TestAppHelmOp_RefusedTakeoverSetsReadyCondition: a refused takeover is
// surfaced on the workload, not only in the operator log.
func TestAppHelmOp_RefusedTakeoverSetsReadyCondition(t *testing.T) {
	w := appHelmOpWorkload([]string{appTestDownID}, []string{"admin-helmop"})
	_, r := newAppHelmOpFixture(t, nil, browserHelmOp("fleet-default", "admin-helmop", downstreamTarget(appTestDownID)))

	if _, _, err := r.reconcileStatus(context.Background(), w); err == nil {
		t.Fatalf("reconcileStatus: want the refusal error")
	}
	c := readyCondition(w)
	if c == nil || c.Status != metav1.ConditionFalse || c.Reason != reasonHelmOpOwnershipConflict {
		t.Fatalf("Ready condition: got %+v, want False/%s", c, reasonHelmOpOwnershipConflict)
	}
	if !strings.Contains(c.Message, "admin-helmop") {
		t.Errorf("Ready message %q should name the HelmOp", c.Message)
	}
}

// TestAppHelmOp_MissingClusterRepoSetsReadyCondition: a render failure (here
// the chart's ClusterRepo is gone) is surfaced on the workload, and cleared by
// the next successful render.
func TestAppHelmOp_MissingClusterRepoSetsReadyCondition(t *testing.T) {
	w := appHelmOpWorkload([]string{appTestDownID}, []string{appTestBrowserName})
	w.Spec.Source.App.ChartRepo = "missing-repo"
	_, r := newAppHelmOpFixture(t, nil)

	if _, _, err := r.reconcileStatus(context.Background(), w); err == nil {
		t.Fatalf("reconcileStatus: want the render error")
	}
	c := readyCondition(w)
	if c == nil || c.Status != metav1.ConditionFalse || c.Reason != reasonHelmOpRenderFailed {
		t.Fatalf("Ready condition: got %+v, want False/%s", c, reasonHelmOpRenderFailed)
	}
	if !strings.Contains(c.Message, "missing-repo") {
		t.Errorf("Ready message %q should name the repo", c.Message)
	}

	w.Spec.Source.App.ChartRepo = appTestRepo
	if _, _, err := r.reconcileStatus(context.Background(), w); err != nil {
		t.Fatalf("second reconcileStatus: %v", err)
	}
	if c := readyCondition(w); c != nil && c.Reason == reasonHelmOpRenderFailed {
		t.Errorf("Ready condition %+v must be cleared once the HelmOp renders", c)
	}
}

// TestAppHelmOp_SuseVendorWiresCombinedPullSecret is the SUSE counterpart of
// TestAppHelmOp_NvidiaVendorWiresNgcSecrets: a suse-ai chart's HelmOp references
// the operator's combined pull secret (which carries the AppCollection
// credentials) at the pod-spec and global paths, as the browser did.
func TestAppHelmOp_SuseVendorWiresCombinedPullSecret(t *testing.T) {
	userSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "ac-user", Namespace: appTestOpNS},
		Data:       map[string][]byte{"username": []byte("ac-user")},
	}
	tokenSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "ac-token", Namespace: appTestOpNS},
		Data:       map[string][]byte{"token": []byte("ac-token")},
	}
	settings := &aiplatformv1alpha1.Settings{
		ObjectMeta: metav1.ObjectMeta{Name: operatorSettingsName, Namespace: appTestOpNS},
		Spec: aiplatformv1alpha1.SettingsSpec{
			ApplicationCollection: aiplatformv1alpha1.ApplicationCollectionSettings{
				UserSecretRef:  &aiplatformv1alpha1.SecretKeyRef{Name: "ac-user", Key: "username"},
				TokenSecretRef: &aiplatformv1alpha1.SecretKeyRef{Name: "ac-token", Key: "token"},
			},
		},
	}
	c, r := newAppHelmOpFixture(t, settings, userSecret, tokenSecret)
	w := appHelmOpWorkload([]string{appTestDownID}, []string{"my-app-bundle"})

	if err := r.ensureAppHelmOp(context.Background(), w); err != nil {
		t.Fatalf("ensureAppHelmOp: %v", err)
	}

	ho := getAppHelmOp(t, c, "fleet-default", "my-app-bundle")
	vals, _, _ := unstructured.NestedMap(ho.Object, "spec", "helm", "values")
	wantRef := func(path string, v any) {
		t.Helper()
		list, ok := v.([]any)
		if !ok || len(list) != 1 {
			t.Fatalf("%s = %#v, want one entry", path, v)
		}
		if entry, ok := list[0].(map[string]any); !ok || entry["name"] != combinedPullSecretName {
			t.Errorf("%s[0] = %#v, want {name: %q}", path, list[0], combinedPullSecretName)
		}
	}
	wantRef("imagePullSecrets", vals["imagePullSecrets"])
	global, _ := vals["global"].(map[string]any)
	wantRef("global.imagePullSecrets", global["imagePullSecrets"])
	if _, ok := global["ngcImagePullSecretName"]; ok {
		t.Errorf("suse-ai App must not set global.ngcImagePullSecretName")
	}
	if got := helmOpReplicas(ho); got != 2 {
		t.Errorf("spec.helm.values.replicas: got %d want 2", got)
	}

	// The combined secret is recorded for delivery to the target namespace, and
	// it carries the AppCollection credentials.
	var delivered bool
	for _, d := range w.Status.PullSecretDeliveries {
		if d.Namespace == appTestTargetNS && slices.Contains(d.Names, combinedPullSecretName) {
			delivered = true
		}
	}
	if !delivered {
		t.Errorf("PullSecretDeliveries = %+v, want %q for %q", w.Status.PullSecretDeliveries, combinedPullSecretName, appTestTargetNS)
	}
	auths := map[string]any{}
	r.addSUSESettingsAuths(context.Background(), auths)
	if _, ok := auths[defaultAppCollectionHost]; !ok {
		t.Errorf("combined pull secret auths = %v, want an entry for %s", auths, defaultAppCollectionHost)
	}
}
