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
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	aiplatformv1alpha1 "github.com/SUSE/aif-operator/api/v1alpha1"
)

// gitOpsStatusHelmOp is the UI's App GitOps HelmOp for gitOpsAppWorkload,
// carrying a secret in its values.
func gitOpsStatusHelmOp() *unstructured.Unstructured {
	ho := browserHelmOp("fleet-default", appTestBrowserName, downstreamTarget(appTestDownID))
	_ = unstructured.SetNestedField(ho.Object, map[string]any{"apiKey": "s3cr3t"}, "spec", "helm", "values")
	return ho
}

// A HelmOp that is not the workload's is never read: its values are not
// copied, its disappearance is not taken for the workload's, and the conflict
// shows on Ready.
func TestGitOpsStatus_IgnoresAnotherWorkloadsHelmOp(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*unstructured.Unstructured)
		why    string
	}{
		{"labelled for another workload", func(ho *unstructured.Unstructured) {
			ho.SetLabels(map[string]string{workloadUIDLabel: "uid-victim"})
		}, "owned by workload uid-victim"},
		{"unlabelled, another chart", func(ho *unstructured.Unstructured) {
			_ = unstructured.SetNestedField(ho.Object, "oci://other.example.com/charts/ollama", "spec", "helm", "repo")
		}, "deploys chart"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := gitOpsAppWorkload(appTestBrowserName)
			w.Annotations = map[string]string{gitSyncAnnotation: "prior-hash"}
			ho := gitOpsStatusHelmOp()
			tc.mutate(ho)
			c, r := newAppHelmOpFixture(t, nil, ho, w)

			if err := r.reconcileGitOpsStatus(context.Background(), w); err != nil {
				t.Fatalf("reconcileGitOpsStatus: %v", err)
			}
			if got := w.Annotations[gitSyncAnnotation]; got != "prior-hash" {
				t.Fatalf("last-git-sync = %q, want it untouched", got)
			}
			if got := string(w.Spec.ComponentValues[0].Values.Raw); got != `{"replicas":2}` {
				t.Fatalf("componentValues = %s, want the foreign HelmOp's values not copied", got)
			}
			ready := readyCondition(w)
			if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != reasonHelmOpOwnershipConflict ||
				!strings.Contains(ready.Message, tc.why) || !strings.Contains(ready.Message, appTestBrowserName) {
				t.Fatalf("Ready = %+v, want False/%s naming %s and %q", ready, reasonHelmOpOwnershipConflict, appTestBrowserName, tc.why)
			}
			if w.Status.ClusterStatuses != nil {
				t.Fatalf("clusterStatuses = %v, want none mirrored", w.Status.ClusterStatuses)
			}
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(w), &aiplatformv1alpha1.AIWorkload{}); err != nil {
				t.Fatalf("workload must not be deleted: %v", err)
			}
		})
	}
}

// The UI's unlabelled HelmOp and an owner-labelled one are the workload's:
// their values are synced, and an earlier ownership refusal is cleared.
func TestGitOpsStatus_SyncsOwnHelmOp(t *testing.T) {
	for _, tc := range []struct{ name, owner string }{
		{"the UI's unlabelled HelmOp", ""},
		{"labelled with the workload's UID", "uid-my-app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := gitOpsAppWorkload(appTestBrowserName)
			setCondition(&w.Status.Conditions, conditionTypeReady, metav1.ConditionFalse, reasonHelmOpOwnershipConflict, "earlier refusal", w.Generation)
			ho := gitOpsStatusHelmOp()
			if tc.owner != "" {
				ho.SetLabels(map[string]string{workloadUIDLabel: tc.owner})
			}
			_, r := newAppHelmOpFixture(t, nil, ho, w)

			if err := r.reconcileGitOpsStatus(context.Background(), w); err != nil {
				t.Fatalf("reconcileGitOpsStatus: %v", err)
			}
			if w.Annotations[gitSyncAnnotation] == "" {
				t.Fatalf("last-git-sync not set: the workload's own HelmOp was not synced")
			}
			if got := string(w.Spec.ComponentValues[0].Values.Raw); got != `{"apiKey":"s3cr3t"}` {
				t.Fatalf("componentValues = %s, want the HelmOp's values", got)
			}
			if c := readyCondition(w); c != nil && c.Reason == reasonHelmOpOwnershipConflict {
				t.Fatalf("the earlier ownership refusal was not cleared: %+v", c)
			}
		})
	}
}