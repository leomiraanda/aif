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
	"reflect"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	aiplatformv1alpha1 "github.com/SUSE/aif-operator/api/v1alpha1"
	"github.com/SUSE/aif-operator/internal/naming"
)

var localTarget = map[string]any{"clusterName": "local"}

// unlabelledBlueprintHelmOp is a HelmOp without an owner label in fleet-local
// with the given targets.
func unlabelledBlueprintHelmOp(name string, targets ...any) *unstructured.Unstructured {
	ho := seedHelmOp(name, "", false)
	ho.SetLabels(nil)
	if targets != nil {
		_ = unstructured.SetNestedSlice(ho.Object, targets, "spec", "targets")
	}
	return ho
}

func TestBlueprintNameDerivable(t *testing.T) {
	long := strings.Repeat("a", 60)
	for _, tc := range []struct {
		workload, name string
		want           bool
	}{
		{"wl", "wl-comp", true},
		{"wl", blueprintBundleName("wl", "Some Chart"), true},
		{"wl", "wl-", false},
		{"wl", "wl", false},
		{"wl", "admin-helmop", false},
		{"wl", "wlx-comp", false},
		{"wl-a", "wl-comp", false},
		// Truncated names: the hash suffix replaces the tail of w.Name.
		{long, blueprintBundleName(long, "comp"), true},
		{long, blueprintBundleName(long, "other-chart"), true},
		{long, strings.Repeat("a", 56) + "-zz", false}, // suffix length does not match the head
		{long, strings.Repeat("a", 55) + "-abcdef", false},
		{long, strings.Repeat("b", 56) + "-abcdef", false},
		{long, strings.Repeat("a", 56) + "-ABCDEF", false},
	} {
		if got := blueprintNameDerivable(tc.workload, tc.name); got != tc.want {
			t.Errorf("blueprintNameDerivable(%q, %q) = %v, want %v", tc.workload, tc.name, got, tc.want)
		}
	}
	// Every derived name of a long workload passes, whatever the suffix length.
	for _, chart := range []string{"a", "b", "comp", "x1", "very-long-chart-name", "q", "zz", "ollama", "open-webui"} {
		if name := blueprintBundleName(long+"b", chart); !blueprintNameDerivable(long+"b", name) {
			t.Errorf("derived name %q of %q refused", name, long+"b")
		}
	}
}

func TestBlueprintMayClaimUnlabelled(t *testing.T) {
	w := switchWorkload() // "wl", targets [local]
	w.Spec.TargetClusters = []string{"local", "c-down"}
	w.Spec.FleetBundleNames = []string{"wl-comp", "admin-helmop"}
	down := downstreamTarget("c-down")
	for _, tc := range []struct {
		name    string
		ns      string
		obj     string
		targets []any
		want    bool
	}{
		{"genuine local", "fleet-local", "wl-comp", []any{localTarget}, true},
		{"genuine downstream", "fleet-default", "wl-comp", []any{down}, true},
		{"name not derivable", "fleet-local", "admin-helmop", []any{localTarget}, false},
		{"derivable but not listed", "fleet-local", "wl-other", []any{localTarget}, false},
		{"foreign cluster", "fleet-default", "wl-comp", []any{downstreamTarget("c-foreign")}, false},
		{"extra target", "fleet-default", "wl-comp", []any{down, downstreamTarget("c-foreign")}, false},
		{"no targets", "fleet-local", "wl-comp", nil, false},
		{"cluster group", "fleet-default", "wl-comp", []any{map[string]any{"clusterGroup": "all"}}, false},
		{"local name in fleet-default (legacy GitOps HelmOp)", "fleet-default", "wl-comp", []any{localTarget}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			obj := unlabelledBlueprintHelmOp(tc.obj, tc.targets...)
			obj.SetNamespace(tc.ns)
			ok, why := blueprintMayClaimUnlabelled(w, obj)
			if ok != tc.want {
				t.Fatalf("ok=%v (%s), want %v", ok, why, tc.want)
			}
			if !ok && why == "" {
				t.Fatalf("refusal without a reason")
			}
		})
	}
}

// A Blueprint workload whose fleetBundleNames names an object it could not have
// created, or one targeting clusters it does not, neither labels nor deletes it.
func TestBlueprint_UnprovableUnlabelledHelmOpIsNotClaimed(t *testing.T) {
	for _, tc := range []struct {
		name, obj string
		targets   []any
	}{
		{"name not derivable", "admin-helmop", []any{localTarget}},
		{"foreign cluster", "wl-comp", []any{downstreamTarget("c-foreign")}},
		{"extra target", "wl-comp", []any{localTarget, downstreamTarget("c-foreign")}},
		{"no targets", "wl-comp", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := switchWorkload()
			w.Spec.FleetBundleNames = []string{tc.obj}
			ho := unlabelledBlueprintHelmOp(tc.obj, tc.targets...)
			b := legacyBundle(tc.obj)
			unstructured.RemoveNestedField(b.Object, "spec", "targets")
			if tc.targets != nil {
				_ = unstructured.SetNestedSlice(b.Object, tc.targets, "spec", "targets")
			}
			r, c := switchReconciler(t, ho, b)
			rec := record.NewFakeRecorder(16)
			r.Recorder = rec

			if _, err := r.backfillOwnerLabels(context.Background(), w); err != nil {
				t.Fatal(err)
			}
			if got, _ := objExists(t, c, true, tc.obj); got.GetLabels()[workloadUIDLabel] != "" {
				t.Fatalf("HelmOp labelled %v, want it left alone", got.GetLabels())
			}
			if got, _ := objExists(t, c, false, tc.obj); got.GetLabels()[workloadUIDLabel] != "" {
				t.Fatalf("Bundle labelled %v, want it left alone", got.GetLabels())
			}
			if len(rec.Events) == 0 {
				t.Fatalf("no Warning event for the refused claim")
			}

			if err := r.deleteWorkloadFleetObjects(context.Background(), w, tc.obj); err != nil {
				t.Fatal(err)
			}
			if _, ok := objExists(t, c, true, tc.obj); !ok {
				t.Fatalf("unprovable HelmOp deleted with the workload")
			}
			if _, ok := objExists(t, c, false, tc.obj); !ok {
				t.Fatalf("unprovable Bundle deleted with the workload")
			}
		})
	}
}

// A genuine pre-label object (derivable name, targets exactly the workload's
// clusters) is still labelled by the backfill and deleted with the workload.
func TestBlueprint_GenuineLegacyHelmOpIsClaimedAndDeleted(t *testing.T) {
	w := switchWorkload()
	w.Spec.FleetBundleNames = []string{switchBundle}
	r, c := switchReconciler(t, unlabelledBlueprintHelmOp(switchBundle, localTarget))
	if _, err := r.backfillOwnerLabels(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if got, _ := objExists(t, c, true, switchBundle); got.GetLabels()[workloadUIDLabel] != switchUID {
		t.Fatalf("labels = %v, want the legacy HelmOp adopted", got.GetLabels())
	}

	// Deleted before the backfill ran: still removed.
	r2, c2 := switchReconciler(t, unlabelledBlueprintHelmOp(switchBundle, localTarget), legacyBundle(switchBundle))
	if err := r2.deleteWorkloadFleetObjects(context.Background(), w, switchBundle); err != nil {
		t.Fatal(err)
	}
	if _, ok := objExists(t, c2, true, switchBundle); ok {
		t.Fatalf("genuine legacy HelmOp survived workload deletion")
	}
	if _, ok := objExists(t, c2, false, switchBundle); ok {
		t.Fatalf("genuine legacy Bundle survived workload deletion")
	}
}

// In GitOps mode a legacy Bundle whose name the workload could not derive is
// not returned for cleanup (its git file would be removed otherwise).
func TestBlueprintGitOps_UnderivableLegacyBundleNotReturnedForCleanup(t *testing.T) {
	w := switchWorkload()
	w.Spec.DeployStrategy = aiplatformv1alpha1.AIWorkloadDeployGitOps
	w.Spec.FleetBundleNames = []string{"admin-bundle", switchBundle}
	r, _ := switchReconciler(t, legacyBundle("admin-bundle"), legacyBundle(switchBundle))
	legacy, err := r.backfillOwnerLabels(context.Background(), w)
	if err != nil {
		t.Fatal(err)
	}
	got := legacy["fleet-local"]
	if len(got) != 1 || got[0].GetName() != switchBundle {
		names := []string{}
		for _, b := range got {
			names = append(names, b.GetName())
		}
		t.Fatalf("legacy Bundles returned = %v, want only %s", names, switchBundle)
	}
}

// Releases 0.2.2/2.0.0 wrote a GitOps component as one HelmOp in fleet-default
// whose targets mixed {clusterName: local} with downstream selectors. It is
// claimable only by a workload that targets local (owning local is required to
// target it).
func TestBlueprintMayClaimUnlabelled_LegacyMixedFleetDefaultHelmOp(t *testing.T) {
	targets := []any{localTarget, downstreamTarget("c-down")}
	for _, tc := range []struct {
		name     string
		clusters []string
		want     bool
	}{
		{"targets local and downstream", []string{"local", "c-down"}, true},
		{"downstream only", []string{"c-down"}, false},
		{"empty targets mean local", nil, false}, // c-down is not targeted
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := switchWorkload()
			w.Spec.TargetClusters = tc.clusters
			w.Spec.FleetBundleNames = []string{"wl-comp"}
			ho := unlabelledBlueprintHelmOp("wl-comp", targets...)
			ho.SetNamespace("fleet-default")
			if ok, why := blueprintMayClaimUnlabelled(w, ho); ok != tc.want {
				t.Fatalf("ok=%v (%s), want %v", ok, why, tc.want)
			}
		})
	}
	// An empty targetClusters list means local, so a local-only legacy object
	// is claimable.
	w := switchWorkload()
	w.Spec.TargetClusters = nil
	w.Spec.FleetBundleNames = []string{"wl-comp"}
	ho := unlabelledBlueprintHelmOp("wl-comp", localTarget)
	if ok, why := blueprintMayClaimUnlabelled(w, ho); !ok {
		t.Fatalf("local-only legacy HelmOp refused for a workload with no targets: %s", why)
	}
}

// renderEnv reconciles a Blueprint workload "wl" with one HelmOp component
// "comp" (derived name wl-comp) targeting c-down, i.e. fleet-default.
func renderEnv(t *testing.T, objs ...client.Object) (*AIWorkloadReconciler, client.Client, *aiplatformv1alpha1.AIWorkload, *record.FakeRecorder) {
	t.Helper()
	scheme := clusterRepoErrorScheme(t)
	w := switchWorkload()
	w.Spec.TargetClusters = []string{"c-down"}
	w.Spec.FleetBundleNames = []string{"wl-comp"}
	bp := &aiplatformv1alpha1.Blueprint{ObjectMeta: metav1.ObjectMeta{Name: naming.BlueprintCRName("mini", "1.0.0")}}
	bp.Spec.Components = []aiplatformv1alpha1.BlueprintComponent{{ChartRepo: "application-collection", ChartName: "comp", ChartVersion: "1.0.0", Vendor: "suse"}}
	repo := repoObj("application-collection", map[string]any{"url": "https://charts.example.com"})
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append([]client.Object{w, bp, repo}, objs...)...).Build()
	rec := record.NewFakeRecorder(32)
	r := &AIWorkloadReconciler{Client: c, Scheme: scheme, OperatorNamespace: "aif-operator", Recorder: rec}
	return r, c, w, rec
}

func getFleetDefaultHelmOp(t *testing.T, c client.Client, name string) *unstructured.Unstructured {
	t.Helper()
	ho := &unstructured.Unstructured{}
	ho.SetGroupVersionKind(helmOpGVK)
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "fleet-default", Name: name}, ho); err != nil {
		t.Fatalf("get HelmOp fleet-default/%s: %v", name, err)
	}
	return ho
}

func fleetDefaultHelmOp(name string, labels map[string]string, targets ...any) *unstructured.Unstructured {
	ho := unlabelledBlueprintHelmOp(name, targets...)
	ho.SetNamespace("fleet-default")
	ho.SetLabels(labels)
	_ = unstructured.SetNestedField(ho.Object, "https://admin.example.com", "spec", "helm", "repo")
	return ho
}

// The render must not overwrite a HelmOp with the derived name that is not
// this workload's: it applies nothing and reports the conflict on Ready.
func TestBlueprintRender_RefusesHelmOpItDoesNotOwn(t *testing.T) {
	for _, tc := range []struct {
		name   string
		labels map[string]string
		target any
	}{
		{"admin's unlabelled HelmOp on other clusters", nil, downstreamTarget("c-admin")},
		{"another workload's HelmOp", map[string]string{workloadUIDLabel: "uid-victim"}, downstreamTarget("c-down")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seed := fleetDefaultHelmOp("wl-comp", tc.labels, tc.target)
			r, c, w, rec := renderEnv(t, seed)
			before := getFleetDefaultHelmOp(t, c, "wl-comp")

			if _, _, err := r.reconcileBlueprintStatus(context.Background(), w); err != nil {
				t.Fatalf("reconcile: %v", err)
			}
			after := getFleetDefaultHelmOp(t, c, "wl-comp")
			if !reflect.DeepEqual(before.Object["spec"], after.Object["spec"]) || !reflect.DeepEqual(before.GetLabels(), after.GetLabels()) {
				t.Fatalf("HelmOp changed:\nbefore labels=%v spec=%v\nafter labels=%v spec=%v",
					before.GetLabels(), before.Object["spec"], after.GetLabels(), after.Object["spec"])
			}
			ready := meta.FindStatusCondition(w.Status.Conditions, conditionTypeReady)
			if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != reasonHelmOpOwnershipConflict {
				t.Fatalf("Ready = %+v, want False/%s", ready, reasonHelmOpOwnershipConflict)
			}
			found := false
			for len(rec.Events) > 0 {
				if e := <-rec.Events; strings.Contains(e, reasonHelmOpOwnershipConflict) && strings.Contains(e, "wl-comp") {
					found = true
				}
			}
			if !found {
				t.Fatalf("no %s Warning event", reasonHelmOpOwnershipConflict)
			}
		})
	}
}

// The render still writes over its own labelled HelmOp and over an unlabelled
// legacy one it can prove is its own.
func TestBlueprintRender_RendersOverOwnedOrClaimableHelmOp(t *testing.T) {
	for _, tc := range []struct {
		name   string
		labels map[string]string
	}{
		{"own labelled", map[string]string{workloadUIDLabel: switchUID}},
		{"claimable unlabelled legacy", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, c, w, _ := renderEnv(t, fleetDefaultHelmOp("wl-comp", tc.labels, downstreamTarget("c-down")))
			if _, _, err := r.reconcileBlueprintStatus(context.Background(), w); err != nil {
				t.Fatalf("reconcile: %v", err)
			}
			ho := getFleetDefaultHelmOp(t, c, "wl-comp")
			if ho.GetLabels()[workloadUIDLabel] != switchUID {
				t.Fatalf("labels = %v, want this workload's owner label", ho.GetLabels())
			}
			if repo, _, _ := unstructured.NestedString(ho.Object, "spec", "helm", "repo"); repo == "https://admin.example.com" {
				t.Fatalf("spec.helm.repo = %q, want the rendered repo", repo)
			}
			if ready := meta.FindStatusCondition(w.Status.Conditions, conditionTypeReady); ready != nil && ready.Reason == reasonHelmOpOwnershipConflict {
				t.Fatalf("Ready = %+v, want no ownership conflict", ready)
			}
		})
	}
}

// The embedded-chart Bundle path refuses an existing Bundle it does not own
// and writes nothing.
func TestBlueprintRender_EmbeddedBundleRefusesBundleItDoesNotOwn(t *testing.T) {
	for _, tc := range []struct {
		name   string
		labels map[string]string
		target any
	}{
		{"unlabelled on other clusters", nil, downstreamTarget("c-admin")},
		{"another workload's", map[string]string{workloadUIDLabel: "uid-victim"}, localTarget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme := gitRepoTestScheme()
			repo := repoObj("rancher-charts", map[string]any{
				"gitRepo": "https://git.rancher.io/charts", "gitBranch": "release-v2.14",
			})
			tgz := makeChartTgz(t, map[string]string{
				"rancher-ai-agent/Chart.yaml":        "apiVersion: v2\nname: rancher-ai-agent\nversion: 109.0.1\n",
				"rancher-ai-agent/templates/cm.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n",
			})
			seed := seedBundle("wl-agent", tc.labels, false)
			_ = unstructured.SetNestedSlice(seed.Object, []any{tc.target}, "spec", "targets")
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(repo, seed).Build()
			r := &AIWorkloadReconciler{Client: cl, Scheme: scheme, ChartFetcher: fakeChartFetcher{tgz: tgz}}
			w := &aiplatformv1alpha1.AIWorkload{}
			w.Name = "wl"
			w.UID = switchUID
			w.Spec.TargetClusters = []string{"local"}
			w.Spec.FleetBundleNames = []string{"wl-agent"}

			_, err := r.ensureBlueprintHelmOp(context.Background(), w, gitComponent(), "wl-agent")
			var conflict *helmOpOwnershipError
			if !stderrors.As(err, &conflict) {
				t.Fatalf("err = %v, want a helmOpOwnershipError", err)
			}
			got, _ := objExists(t, cl, false, "wl-agent")
			if !reflect.DeepEqual(got.Object["spec"], seed.Object["spec"]) || !reflect.DeepEqual(got.GetLabels(), seed.GetLabels()) {
				t.Fatalf("Bundle changed: labels=%v spec=%v", got.GetLabels(), got.Object["spec"])
			}
		})
	}
}
