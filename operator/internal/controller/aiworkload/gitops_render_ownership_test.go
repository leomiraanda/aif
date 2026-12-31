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
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	aiplatformv1alpha1 "github.com/SUSE/aif-operator/api/v1alpha1"
	"github.com/SUSE/aif-operator/internal/naming"
)

func requireOwnershipError(t *testing.T, err error) {
	t.Helper()
	var conflict *helmOpOwnershipError
	if !stderrors.As(err, &conflict) {
		t.Fatalf("want a helmOpOwnershipError, got %v", err)
	}
}

// Same-named workloads in two namespaces derive the same file name: the second
// must not overwrite the first one's file.
func TestGitOpsRender_RefusesToOverwriteAnotherWorkloadsFile(t *testing.T) {
	e := newGitOpsSwitchEnv(t)
	foreign := publishedDoc(unlabelledBlueprintHelmOp(gitOpsSwitchBundle, localTarget), "uid-other")
	seedGitOpsFile(t, e.remote, gitOpsSwitchBundle, foreign)

	requireOwnershipError(t, e.render(t, gitOpsSwitchBundle))
	if got := readBlueprintGitOpsFile(t, e.remote, gitOpsFilePath(gitOpsSwitchBundle)); got != gitContent(t, foreign) {
		t.Fatalf("another workload's file was overwritten:\n%s", got)
	}
}

// An unlabelled file the workload cannot claim (its name is not in
// fleetBundleNames) is not overwritten.
func TestGitOpsRender_RefusesUnprovenUnlabelledFile(t *testing.T) {
	e := newGitOpsSwitchEnv(t)
	legacy := publishedDoc(unlabelledBlueprintHelmOp(gitOpsSwitchBundle, localTarget), "")
	seedGitOpsFile(t, e.remote, gitOpsSwitchBundle, legacy)

	requireOwnershipError(t, e.render(t, gitOpsSwitchBundle))
	if got := readBlueprintGitOpsFile(t, e.remote, gitOpsFilePath(gitOpsSwitchBundle)); got != gitContent(t, legacy) {
		t.Fatalf("an unproven unlabelled file was overwritten:\n%s", got)
	}
}

// A file a release before 2.3 published (unlabelled, name listed and
// derivable, targets the workload's clusters) is republished with the label.
func TestGitOpsRender_RepublishesOwnLegacyHelmOpFile(t *testing.T) {
	e := newGitOpsSwitchEnv(t)
	e.w.Spec.FleetBundleNames = []string{gitOpsSwitchBundle}
	seedGitOpsFile(t, e.remote, gitOpsSwitchBundle, publishedDoc(unlabelledBlueprintHelmOp(gitOpsSwitchBundle, localTarget), ""))

	if err := e.render(t, gitOpsSwitchBundle); err != nil {
		t.Fatalf("render: %v", err)
	}
	for _, d := range gitOpsDocs(t, e.remote, gitOpsSwitchBundle) {
		if got := (&unstructured.Unstructured{Object: d}).GetLabels()[workloadUIDLabel]; got != switchUID {
			t.Fatalf("republished document labelled %q, want %q", got, switchUID)
		}
	}
}

// No file yet, but another workload's HelmOp of that name exists: publishing
// would make the GitRepo take it over.
func TestGitOpsRender_RefusesWhenAnotherWorkloadsHelmOpExists(t *testing.T) {
	e := newGitOpsSwitchEnv(t, seedHelmOp(gitOpsSwitchBundle, "uid-other", false))
	seedGitOpsFile(t, e.remote, "dummy", map[string]any{})

	requireOwnershipError(t, e.render(t, gitOpsSwitchBundle))
	if gitOpsFileExists(t, e.remote, gitOpsFilePath(gitOpsSwitchBundle)) {
		t.Fatalf("published over another workload's HelmOp")
	}
}

// The same for an embedded-chart component (Kustomize overlay) and a Bundle.
func TestGitOpsRender_EmbeddedRefusesWhenAnotherWorkloadsBundleExists(t *testing.T) {
	e := newGitOpsSwitchEnv(t, seedBundle(gitOpsSwitchBundle, map[string]string{workloadUIDLabel: "uid-other"}, false))
	e.addOverlay()
	seedGitOpsFile(t, e.remote, "dummy", map[string]any{})

	requireOwnershipError(t, e.render(t, gitOpsSwitchBundle))
	if gitOpsFileExists(t, e.remote, gitOpsFilePath(gitOpsSwitchBundle)) {
		t.Fatalf("published over another workload's Bundle")
	}
}

// A refused render surfaces as Ready=False/HelmOpOwnershipConflict with a
// Warning event, the way FleetBundle refusals do.
func TestGitOpsRender_RefusalSetsReadyCondition(t *testing.T) {
	remote := newBlueprintGitOpsRemote(t)
	foreign := publishedDoc(unlabelledBlueprintHelmOp(switchBundle, localTarget), "uid-other")
	seedGitOpsFile(t, remote, switchBundle, foreign)

	scheme := clusterRepoErrorScheme(t)
	w := switchWorkload() // Blueprint mini 1.0.0, "wl", uid-1, targets local
	w.Spec.DeployStrategy = aiplatformv1alpha1.AIWorkloadDeployGitOps
	w.Spec.FleetBundleNames = []string{switchBundle}
	bp := &aiplatformv1alpha1.Blueprint{ObjectMeta: metav1.ObjectMeta{Name: naming.BlueprintCRName("mini", "1.0.0")}}
	bp.Spec.Components = []aiplatformv1alpha1.BlueprintComponent{{ChartRepo: "application-collection", ChartName: "comp", ChartVersion: "1.0.0", Vendor: "suse"}}
	repo := repoObj("application-collection", map[string]any{"url": "https://charts.example.com"})
	settings := &aiplatformv1alpha1.Settings{
		ObjectMeta: metav1.ObjectMeta{Name: operatorSettingsName, Namespace: "aif-operator"},
		Spec: aiplatformv1alpha1.SettingsSpec{
			Fleet: aiplatformv1alpha1.FleetSettings{GitRepoSource: aiplatformv1alpha1.GitRepoSource{RepoURL: remote, Branch: "main"}},
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(w, bp, repo, settings).Build()
	rec := record.NewFakeRecorder(32)
	r := &AIWorkloadReconciler{Client: c, Scheme: scheme, OperatorNamespace: "aif-operator", Recorder: rec}

	res, _, err := r.reconcileBlueprintStatus(context.Background(), w)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if res.RequeueAfter != time.Minute {
		t.Fatalf("RequeueAfter = %v, want 1m to pick up the conflict being resolved", res.RequeueAfter)
	}
	ready := meta.FindStatusCondition(w.Status.Conditions, conditionTypeReady)
	if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != reasonHelmOpOwnershipConflict ||
		!strings.Contains(ready.Message, "workloads/wl-comp.yaml") {
		t.Fatalf("Ready = %+v, want False/%s naming workloads/wl-comp.yaml", ready, reasonHelmOpOwnershipConflict)
	}
	requireEvent(t, rec, reasonHelmOpOwnershipConflict)
	if got := readBlueprintGitOpsFile(t, remote, gitOpsFilePath(switchBundle)); got != gitContent(t, foreign) {
		t.Fatalf("another workload's file was overwritten:\n%s", got)
	}
}