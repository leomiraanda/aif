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

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	aiplatformv1alpha1 "github.com/SUSE/aif-operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apiserver/pkg/authentication/user"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// fakeTargets denies the clusters in denied, or fails with err; it records
// every list it was asked about.
type fakeTargets struct {
	denied map[string]bool
	err    error
	calls  [][]string
}

func (f *fakeTargets) CheckTargets(_ context.Context, _ user.Info, ids []string) error {
	f.calls = append(f.calls, slices.Clone(ids))
	if f.err != nil {
		return f.err
	}
	var d []string
	for _, id := range ids {
		if f.denied[id] {
			d = append(d, id)
		}
	}
	if len(d) > 0 {
		return fmt.Errorf("%w: denied: %s", ErrTargetForbidden, strings.Join(d, ", "))
	}
	return nil
}

func targetsHandler(t *testing.T, targets *fakeTargets, objs ...client.Object) (http.Handler, client.Client) {
	t.Helper()
	s := kruntime.NewScheme()
	if err := aiplatformv1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(s).
		WithStatusSubresource(&aiplatformv1alpha1.AIWorkload{}).
		WithObjects(objs...).Build()
	h := NewAIWorkloadHandler(c)
	h.targets = targets
	return newTestMux(h), c
}

func appSpec(targets ...string) map[string]any {
	return map[string]any{
		"displayName":     "W",
		"targetNamespace": "my-ns",
		"deployStrategy":  "FleetBundle",
		"targetClusters":  targets,
		"source": map[string]any{
			"sourceType": "App",
			"app": map[string]any{
				"chartRepo": "suse-ai", "chartName": "ollama", "chartVersion": "1.0.0", "release": "ollama",
			},
		},
	}
}

func existingWorkload(sourceType aiplatformv1alpha1.AIWorkloadSourceType, targets ...string) *aiplatformv1alpha1.AIWorkload {
	wl := &aiplatformv1alpha1.AIWorkload{ObjectMeta: metav1.ObjectMeta{Name: "w1", Namespace: "default"}}
	wl.Spec.DisplayName = "W"
	wl.Spec.TargetNamespace = "my-ns"
	wl.Spec.TargetClusters = targets
	wl.Spec.Source.SourceType = sourceType
	return wl
}

func doJSON(h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	var r *http.Request
	if body != nil {
		b, _ := json.Marshal(body)
		r = httptest.NewRequest(method, path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestTargets_CreateDeniedTarget(t *testing.T) {
	h, c := targetsHandler(t, &fakeTargets{denied: map[string]bool{"c-other": true}})

	w := doJSON(h, "POST", "/api/v1/namespaces/default/aiworkloads",
		map[string]any{"metadata": map[string]any{"name": "w1"}, "spec": appSpec("c-own", "c-other")})

	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "c-other") {
		t.Fatalf("expected 403 naming c-other, got %d: %s", w.Code, w.Body.String())
	}
	var list aiplatformv1alpha1.AIWorkloadList
	_ = c.List(context.Background(), &list)
	if len(list.Items) != 0 {
		t.Fatalf("no AIWorkload should be stored, found %d", len(list.Items))
	}
}

func TestTargets_CreateOwnedTargets(t *testing.T) {
	h, _ := targetsHandler(t, &fakeTargets{})

	w := doJSON(h, "POST", "/api/v1/namespaces/default/aiworkloads",
		map[string]any{"metadata": map[string]any{"name": "w1"}, "spec": appSpec("c-own")})

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
}

// The controller deploys a workload with no targets, or an empty target ID,
// to the local cluster, so both are checked as "local".
func TestTargets_CreateWithoutTargetsChecksLocal(t *testing.T) {
	targets := &fakeTargets{denied: map[string]bool{"local": true}}
	h, _ := targetsHandler(t, targets)

	spec := appSpec()
	delete(spec, "targetClusters")
	w := doJSON(h, "POST", "/api/v1/namespaces/default/aiworkloads",
		map[string]any{"metadata": map[string]any{"name": "w1"}, "spec": spec})

	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "local") {
		t.Fatalf("expected 403 naming local, got %d: %s", w.Code, w.Body.String())
	}
}

func TestTargets_CreateEmptyTargetIDChecksLocal(t *testing.T) {
	targets := &fakeTargets{denied: map[string]bool{"local": true}}
	h, _ := targetsHandler(t, targets)

	w := doJSON(h, "POST", "/api/v1/namespaces/default/aiworkloads",
		map[string]any{"metadata": map[string]any{"name": "w1"}, "spec": appSpec("")})

	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "local") {
		t.Fatalf("expected 403 naming local, got %d: %s", w.Code, w.Body.String())
	}
}

func TestTargets_UpdateRemovingDeniedTargetRejected(t *testing.T) {
	h, c := targetsHandler(t, &fakeTargets{denied: map[string]bool{"c-other": true}},
		existingWorkload(aiplatformv1alpha1.AIWorkloadSourceApp, "c-other"))

	w := doJSON(h, "PATCH", "/api/v1/namespaces/default/aiworkloads/w1",
		map[string]any{"metadata": map[string]any{"name": "w1"}, "spec": appSpec("c-own")})

	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
	}
	got := &aiplatformv1alpha1.AIWorkload{}
	_ = c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "w1"}, got)
	if !slices.Equal(got.Spec.TargetClusters, []string{"c-other"}) {
		t.Fatalf("existing workload must be unchanged, targets now %v", got.Spec.TargetClusters)
	}
}

func TestTargets_DeleteDeniedTarget(t *testing.T) {
	h, c := targetsHandler(t, &fakeTargets{denied: map[string]bool{"c-other": true}},
		existingWorkload(aiplatformv1alpha1.AIWorkloadSourceApp, "c-other"))

	w := doJSON(h, "DELETE", "/api/v1/namespaces/default/aiworkloads/w1", nil)

	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "w1"}, &aiplatformv1alpha1.AIWorkload{}); err != nil {
		t.Fatalf("workload must still exist: %v", err)
	}
}

func TestTargets_DeleteMissingIs404(t *testing.T) {
	h, _ := targetsHandler(t, &fakeTargets{})

	w := doJSON(h, "DELETE", "/api/v1/namespaces/default/aiworkloads/missing", nil)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestTargets_RetryDeniedTarget(t *testing.T) {
	h, _ := targetsHandler(t, &fakeTargets{denied: map[string]bool{"c-other": true}},
		existingWorkload(aiplatformv1alpha1.AIWorkloadSourceBlueprint, "c-other"))

	w := doJSON(h, "POST", "/api/v1/namespaces/default/aiworkloads/w1/retry", map[string]any{})

	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
	}
}

func TestTargets_CheckErrorIs500(t *testing.T) {
	h, _ := targetsHandler(t, &fakeTargets{err: errors.New("apiserver unavailable")})

	w := doJSON(h, "POST", "/api/v1/namespaces/default/aiworkloads",
		map[string]any{"metadata": map[string]any{"name": "w1"}, "spec": appSpec("c-own")})

	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), ErrCodeInternal) {
		t.Fatalf("expected 500 INTERNAL_ERROR, got %d: %s", w.Code, w.Body.String())
	}
}
