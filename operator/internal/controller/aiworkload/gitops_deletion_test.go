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

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/record"

	aiplatformv1alpha1 "github.com/SUSE/aif-operator/api/v1alpha1"
	igit "github.com/SUSE/aif-operator/internal/git"
)

// seedGitOpsFile commits docs as workloads/<bundleName>.yaml, as another
// workload, an admin, the AIF UI or an earlier release published it.
func seedGitOpsFile(t *testing.T, remote, bundleName string, docs ...map[string]any) {
	t.Helper()
	if _, err := igit.NewForRepo(remote, "main", nil, nil, false).WriteFile(
		context.Background(), gitOpsFilePath(bundleName), gitContent(t, docs...), "seed"); err != nil {
		t.Fatal(err)
	}
}

// gitOpsAppFixture is newAppHelmOpFixture holding w, with the GitOps
// repository at a fresh local remote and a fake event recorder.
func gitOpsAppFixture(t *testing.T, w *aiplatformv1alpha1.AIWorkload) (string, *AIWorkloadReconciler, *record.FakeRecorder) {
	t.Helper()
	remote := newBlueprintGitOpsRemote(t)
	settings := &aiplatformv1alpha1.Settings{
		ObjectMeta: metav1.ObjectMeta{Name: operatorSettingsName, Namespace: appTestOpNS},
		Spec: aiplatformv1alpha1.SettingsSpec{
			Fleet: aiplatformv1alpha1.FleetSettings{GitRepoSource: aiplatformv1alpha1.GitRepoSource{RepoURL: remote, Branch: "main"}},
		},
	}
	_, r := newAppHelmOpFixture(t, settings, w)
	rec := record.NewFakeRecorder(32)
	r.Recorder = rec
	return remote, r, rec
}

// requireEvent fails unless rec recorded an event whose text contains want.
func requireEvent(t *testing.T, rec *record.FakeRecorder, want string) {
	t.Helper()
	for {
		select {
		case e := <-rec.Events:
			if strings.Contains(e, want) {
				return
			}
		default:
			t.Fatalf("no event containing %q", want)
		}
	}
}

func deletingGitOpsAppWorkload(bundleNames ...string) *aiplatformv1alpha1.AIWorkload {
	w := deletingAppWorkload([]string{appTestDownID}, bundleNames)
	w.Spec.DeployStrategy = aiplatformv1alpha1.AIWorkloadDeployGitOps
	return w
}

// Deleting a GitOps workload that lists another workload's file must not
// remove it: Fleet would uninstall that workload's release.
func TestGitOpsDeletion_KeepsAnotherWorkloadsFile(t *testing.T) {
	w := deletingGitOpsAppWorkload("victim-bundle")
	remote, r, rec := gitOpsAppFixture(t, w)
	seedGitOpsFile(t, remote, "victim-bundle",
		publishedDoc(browserHelmOp("fleet-default", "victim-bundle", downstreamTarget(appTestDownID)), "uid-victim"))

	if _, err := r.handleDeletion(context.Background(), w); err != nil {
		t.Fatalf("handleDeletion: %v", err)
	}
	if !gitOpsFileExists(t, remote, gitOpsFilePath("victim-bundle")) {
		t.Fatalf("another workload's file was removed")
	}
	requireEvent(t, rec, reasonHelmOpOwnershipConflict)
}

// An unlabelled file the workload cannot prove (here: another chart) is kept.
func TestGitOpsDeletion_KeepsUnprovenUnlabelledFile(t *testing.T) {
	w := deletingGitOpsAppWorkload(appTestBrowserName)
	remote, r, rec := gitOpsAppFixture(t, w)
	ho := browserHelmOp("fleet-default", appTestBrowserName, downstreamTarget(appTestDownID))
	_ = unstructured.SetNestedField(ho.Object, "oci://other.example.com/charts/ollama", "spec", "helm", "repo")
	seedGitOpsFile(t, remote, appTestBrowserName, publishedDoc(ho, ""))

	if _, err := r.handleDeletion(context.Background(), w); err != nil {
		t.Fatalf("handleDeletion: %v", err)
	}
	if !gitOpsFileExists(t, remote, gitOpsFilePath(appTestBrowserName)) {
		t.Fatalf("an unproven unlabelled file was removed")
	}
	requireEvent(t, rec, "deploys chart")
}

// The AIF UI publishes an App GitOps workload's HelmOp without an owner label;
// it is still removed with its workload.
func TestGitOpsDeletion_RemovesOwnAppFile(t *testing.T) {
	w := deletingGitOpsAppWorkload(appTestBrowserName)
	remote, r, _ := gitOpsAppFixture(t, w)
	seedGitOpsFile(t, remote, appTestBrowserName,
		publishedDoc(browserHelmOp("fleet-default", appTestBrowserName, downstreamTarget(appTestDownID)), ""))

	if _, err := r.handleDeletion(context.Background(), w); err != nil {
		t.Fatalf("handleDeletion: %v", err)
	}
	if gitOpsFileExists(t, remote, gitOpsFilePath(appTestBrowserName)) {
		t.Fatalf("the workload's own file was kept")
	}
}

// Blueprint workloads: the owner label proves the file; an unlabelled file
// from a release before 2.3 must pass blueprintMayClaimUnlabelled.
func TestDeleteGitFileByName_Blueprint(t *testing.T) {
	for _, tc := range []struct {
		name        string
		bundleNames []string
		owner, file string
		removed     bool
	}{
		{"own labelled file", []string{"wl-comp"}, switchUID, "wl-comp", true},
		{"own legacy unlabelled file", []string{"wl-comp"}, "", "wl-comp", true},
		{"another workload's file", []string{"other-comp"}, "uid-other", "other-comp", false},
		{"unlabelled file the workload cannot derive", []string{"other-comp"}, "", "other-comp", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := switchWorkload() // Blueprint workload aif-operator/wl, uid-1, targets local
			w.Spec.DeployStrategy = aiplatformv1alpha1.AIWorkloadDeployGitOps
			w.Spec.FleetBundleNames = tc.bundleNames
			remote, r, _ := gitOpsAppFixture(t, w)
			seedGitOpsFile(t, remote, tc.file, publishedDoc(unlabelledBlueprintHelmOp(tc.file, localTarget), tc.owner))

			err := r.deleteGitFileByName(context.Background(), w, tc.file)
			if got := !gitOpsFileExists(t, remote, gitOpsFilePath(tc.file)); got != tc.removed {
				t.Fatalf("removed=%v, want %v (err=%v)", got, tc.removed, err)
			}
			var conflict *helmOpOwnershipError
			if tc.removed && err != nil {
				t.Fatalf("delete: %v", err)
			}
			if !tc.removed && !stderrors.As(err, &conflict) {
				t.Fatalf("want a helmOpOwnershipError, got %v", err)
			}
		})
	}
}

// Cleanup removes a stale component's file only while the file is still the
// workload's: here the deployed Fleet objects are its own but the file was
// replaced by another workload's.
func TestGitOpsCleanup_KeepsFileReplacedByAnotherWorkload(t *testing.T) {
	e := newGitOpsSwitchEnv(t)
	e.w.Spec.DeployStrategy = aiplatformv1alpha1.AIWorkloadDeployGitOps
	rec := record.NewFakeRecorder(32)
	e.r.Recorder = rec
	if err := e.render(t, gitOpsSwitchBundle); err != nil {
		t.Fatalf("render: %v", err)
	}
	seedPublished(t, e, gitOpsDocs(t, e.remote, gitOpsSwitchBundle))
	seedGitOpsFile(t, e.remote, gitOpsSwitchBundle,
		publishedDoc(unlabelledBlueprintHelmOp(gitOpsSwitchBundle, localTarget), "uid-other"))

	if err := backfillAndCleanup(e.r, e.w, nil); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if !gitOpsFileExists(t, e.remote, gitOpsFilePath(gitOpsSwitchBundle)) {
		t.Fatalf("cleanup removed a file that is no longer this workload's")
	}
	requireEvent(t, rec, reasonHelmOpOwnershipConflict)
}