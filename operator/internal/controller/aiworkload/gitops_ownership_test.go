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

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	aiplatformv1alpha1 "github.com/SUSE/aif-operator/api/v1alpha1"
)

// publishedDoc is obj as a document of a published file, labelled as owned by
// owner ("" leaves it unlabelled, as releases before 2.3 and the AIF UI wrote it).
func publishedDoc(obj *unstructured.Unstructured, owner string) map[string]any {
	obj = obj.DeepCopy()
	if owner != "" {
		obj.SetLabels(map[string]string{workloadUIDLabel: owner})
	}
	return obj.Object
}

// gitContent is the file the operator publishes for docs.
func gitContent(t *testing.T, docs ...map[string]any) string {
	t.Helper()
	content, err := marshalGitResources(docs)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

// gitOpsAppWorkload is appHelmOpWorkload (UID uid-my-app, target appTestDownID)
// with the GitOps strategy.
func gitOpsAppWorkload(bundleNames ...string) *aiplatformv1alpha1.AIWorkload {
	w := appHelmOpWorkload([]string{appTestDownID}, bundleNames)
	w.Spec.DeployStrategy = aiplatformv1alpha1.AIWorkloadDeployGitOps
	return w
}

func TestCheckGitFileOwnership(t *testing.T) {
	w := switchWorkload() // aif-operator/wl, UID uid-1
	ho := unlabelledBlueprintHelmOp(switchBundle, localTarget)
	other := unlabelledBlueprintHelmOp("wl-other", localTarget)
	secret := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"name": switchBundle, "namespace": "fleet-local"},
	}}
	claimYes := func(*unstructured.Unstructured) (bool, string) { return true, "" }
	claimNo := func(*unstructured.Unstructured) (bool, string) { return false, "it has no owner label and nope" }
	yamlOwn := "apiVersion: fleet.cattle.io/v1alpha1\nkind: HelmOp\nmetadata:\n  name: wl-comp\n  namespace: fleet-local\n" +
		"  labels:\n    ai-factory.suse.com/workload-uid: uid-1\n---\n" +
		"apiVersion: fleet.cattle.io/v1alpha1\nkind: HelmOp\nmetadata:\n  name: wl-comp\n  namespace: fleet-default\n" +
		"  labels:\n    ai-factory.suse.com/workload-uid: uid-1\n"

	for _, tc := range []struct {
		name, content string
		claim         unlabelledClaim
		wantErr       string // "" means allowed
	}{
		{"own labelled", gitContent(t, publishedDoc(ho, switchUID)), claimNo, ""},
		{"own YAML documents", yamlOwn, claimNo, ""},
		{"empty file", "", claimNo, ""},
		{"another workload's", gitContent(t, publishedDoc(ho, "uid-other")), claimYes,
			"its HelmOp fleet-local/wl-comp is not this workload's: it is owned by workload uid-other"},
		{"second document another workload's", gitContent(t, publishedDoc(ho, switchUID), publishedDoc(ho, "uid-other")), claimYes,
			"owned by workload uid-other"},
		{"unlabelled, claimed", gitContent(t, publishedDoc(ho, "")), claimYes, ""},
		{"unlabelled, not claimed", gitContent(t, publishedDoc(ho, "")), claimNo, "it has no owner label and nope"},
		{"object of another name", gitContent(t, publishedDoc(other, switchUID)), claimYes, "it holds HelmOp fleet-local/wl-other"},
		{"not a HelmOp or Bundle", gitContent(t, secret.Object), claimYes, "it holds Secret fleet-local/wl-comp"},
		{"unparseable", "{not json", claimYes, "it cannot be parsed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkGitFileOwnership(w, "delete", switchBundle, tc.content, tc.claim)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("want allowed, got %v", err)
				}
				return
			}
			var conflict *helmOpOwnershipError
			if !stderrors.As(err, &conflict) {
				t.Fatalf("want a helmOpOwnershipError, got %v", err)
			}
			const prefix = "refusing to delete workloads/wl-comp.yaml for workload aif-operator/wl (uid-1): "
			if !strings.HasPrefix(err.Error(), prefix) || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %q, want prefix %q and %q", err, prefix, tc.wantErr)
			}
		})
	}
}

func TestAppGitOpsMayClaimUnlabelled(t *testing.T) {
	want := helmChartSource{Repo: appTestRepoURL + "/" + appTestChart}
	renamed := "suse-ai-my-ollama-old-ns-c-m-abc123"
	otherChart := browserHelmOp("fleet-default", appTestBrowserName, downstreamTarget(appTestDownID))
	_ = unstructured.SetNestedField(otherChart.Object, "oci://other.example.com/charts/ollama", "spec", "helm", "repo")

	for _, tc := range []struct {
		name string
		w    *aiplatformv1alpha1.AIWorkload
		obj  *unstructured.Unstructured
		ok   bool
		why  string
	}{
		{"the UI's HelmOp", gitOpsAppWorkload(appTestBrowserName),
			browserHelmOp("fleet-default", appTestBrowserName, downstreamTarget(appTestDownID)), true, ""},
		{"listed name the UI no longer derives", gitOpsAppWorkload(renamed),
			browserHelmOp("fleet-default", renamed, downstreamTarget(appTestDownID)), true, ""},
		{"name not listed", gitOpsAppWorkload(appTestBrowserName),
			browserHelmOp("fleet-default", "victim-bundle", downstreamTarget(appTestDownID)), false, "fleetBundleNames"},
		{"another chart", gitOpsAppWorkload(appTestBrowserName), otherChart, false, "deploys chart"},
		{"another cluster", gitOpsAppWorkload(appTestBrowserName),
			browserHelmOp("fleet-default", appTestBrowserName, downstreamTarget("c-m-other")), false, "which this workload does not"},
		{"no targets", gitOpsAppWorkload(appTestBrowserName),
			browserHelmOp("fleet-default", appTestBrowserName), false, "names no target clusters"},
		{"FleetBundle workload", appHelmOpWorkload([]string{appTestDownID}, []string{appTestBrowserName}),
			browserHelmOp("fleet-default", appTestBrowserName, downstreamTarget(appTestDownID)), false, "fleetBundleNames"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok, why := appGitOpsMayClaimUnlabelled(tc.w, tc.obj, want)
			if ok != tc.ok || !strings.Contains(why, tc.why) {
				t.Fatalf("got (%v, %q), want (%v, containing %q)", ok, why, tc.ok, tc.why)
			}
		})
	}
}

func TestUnlabelledClaimFor(t *testing.T) {
	ctx := context.Background()
	_, r := newAppHelmOpFixture(t, nil)
	browser := browserHelmOp("fleet-default", appTestBrowserName, downstreamTarget(appTestDownID))

	// App GitOps: the chart source comes from the workload's ClusterRepo.
	if ok, why := r.unlabelledClaimFor(ctx, gitOpsAppWorkload(appTestBrowserName))(browser); !ok {
		t.Fatalf("the UI's HelmOp refused: %s", why)
	}

	// App GitOps whose ClusterRepo is gone: nothing unlabelled can be proven.
	gone := gitOpsAppWorkload(appTestBrowserName)
	gone.Spec.Source.App.ChartRepo = "deleted-repo"
	if ok, why := r.unlabelledClaimFor(ctx, gone)(browser); ok || !strings.Contains(why, "chart source cannot be resolved") {
		t.Fatalf("got (%v, %q), want a refusal naming the unresolved chart source", ok, why)
	}

	// Every other workload: the Blueprint rule.
	bw := switchWorkload()
	bw.Spec.FleetBundleNames = []string{switchBundle}
	if ok, why := r.unlabelledClaimFor(ctx, bw)(unlabelledBlueprintHelmOp(switchBundle, localTarget)); !ok {
		t.Fatalf("own legacy Blueprint HelmOp refused: %s", why)
	}
	if ok, _ := r.unlabelledClaimFor(ctx, bw)(unlabelledBlueprintHelmOp("wl-other", localTarget)); ok {
		t.Fatalf("a HelmOp not in fleetBundleNames was claimed")
	}
}
