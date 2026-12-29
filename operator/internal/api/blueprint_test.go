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
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	aiplatformv1alpha1 "github.com/SUSE/aif-operator/api/v1alpha1"
	authorizationv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func newBlueprintScheme(t *testing.T) *kruntime.Scheme {
	t.Helper()
	s := kruntime.NewScheme()
	if err := aiplatformv1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func newBlueprintHandler(t *testing.T) http.Handler {
	t.Helper()
	return newBlueprintHandlerWithClient(t, fake.NewClientBuilder().WithScheme(newBlueprintScheme(t)).Build())
}

func newBlueprintHandlerWithClient(t *testing.T, c client.Client) http.Handler {
	t.Helper()
	mux := newTestMux(NewBlueprintHandler(c))
	return mux
}

func TestListBlueprints_Empty(t *testing.T) {
	h := newBlueprintHandler(t)
	req := httptest.NewRequest("GET", "/api/v1/blueprints", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateBlueprint(t *testing.T) {
	h := newBlueprintHandler(t)
	body := map[string]any{
		"spec": map[string]any{
			"displayName": "My AI Stack",
			"version":     "1.0.0",
			"description": "Test blueprint",
			"components": []any{
				map[string]any{
					"chartRepo":    "suse-ai",
					"chartName":    "ollama",
					"chartVersion": "1.0.0",
				},
			},
		},
	}
	b, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/api/v1/blueprints", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var bp aiplatformv1alpha1.Blueprint
	if err := json.Unmarshal(w.Body.Bytes(), &bp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if bp.Name != "my-ai-stack-1-0-0" {
		t.Errorf("expected name my-ai-stack-1-0-0, got %q", bp.Name)
	}
	if bp.Labels[aiplatformv1alpha1.BlueprintNameLabel] != "my-ai-stack" {
		t.Errorf("missing blueprint-name label")
	}
	if bp.Labels[aiplatformv1alpha1.BlueprintVersionLabel] != "1.0.0" {
		t.Errorf("missing blueprint-version label")
	}
}

func TestGetBlueprint(t *testing.T) {
	h := newBlueprintHandler(t)

	// Create first
	body := map[string]any{
		"spec": map[string]any{
			"displayName": "Stack",
			"version":     "2.0.0",
			"components": []any{
				map[string]any{"chartRepo": "r", "chartName": "c", "chartVersion": "1.0.0"},
			},
		},
	}
	b, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/api/v1/blueprints", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	// Get by derived name
	req2 := httptest.NewRequest("GET", "/api/v1/blueprints/stack-2-0-0", nil)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w2.Code, w2.Body.String())
	}
}

func TestDeleteBlueprint(t *testing.T) {
	h := newBlueprintHandler(t)

	// Create first
	body := map[string]any{
		"spec": map[string]any{
			"displayName": "Stack",
			"version":     "3.0.0",
			"components": []any{
				map[string]any{"chartRepo": "r", "chartName": "c", "chartVersion": "1.0.0"},
			},
		},
	}
	b, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/api/v1/blueprints", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	// Delete
	req2 := httptest.NewRequest("DELETE", "/api/v1/blueprints/stack-3-0-0", nil)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req2)
	if w2.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", w2.Code, w2.Body.String())
	}
}

func TestGetBlueprint_NotFound(t *testing.T) {
	h := newBlueprintHandler(t)
	req := httptest.NewRequest("GET", "/api/v1/blueprints/does-not-exist", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestDeleteBlueprint_NotFound(t *testing.T) {
	h := newBlueprintHandler(t)
	req := httptest.NewRequest("DELETE", "/api/v1/blueprints/does-not-exist", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateBlueprint_WrongContentType(t *testing.T) {
	h := newBlueprintHandler(t)
	req := httptest.NewRequest("POST", "/api/v1/blueprints", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateBlueprint_InvalidJSON(t *testing.T) {
	h := newBlueprintHandler(t)
	req := httptest.NewRequest("POST", "/api/v1/blueprints", strings.NewReader(`{"unknown_field": true}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateBlueprint_DuplicateNameVersion_Returns409(t *testing.T) {
	h := newBlueprintHandler(t)
	body := map[string]any{
		"spec": map[string]any{
			"displayName": "My Stack",
			"version":     "1.0.0",
			"components": []any{
				map[string]any{"chartRepo": "r", "chartName": "c", "chartVersion": "1.0.0"},
			},
		},
	}
	b, _ := json.Marshal(body)

	req1 := httptest.NewRequest("POST", "/api/v1/blueprints", bytes.NewReader(b))
	req1.Header.Set("Content-Type", "application/json")
	w1 := httptest.NewRecorder()
	h.ServeHTTP(w1, req1)
	if w1.Code != http.StatusCreated {
		t.Fatalf("first create: expected 201, got %d: %s", w1.Code, w1.Body.String())
	}

	req2 := httptest.NewRequest("POST", "/api/v1/blueprints", bytes.NewReader(b))
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req2)
	if w2.Code != http.StatusConflict {
		t.Fatalf("duplicate create: expected 409, got %d: %s", w2.Code, w2.Body.String())
	}
}

func TestCreateBlueprint_EditSavingExistingVersion_Returns409(t *testing.T) {
	h := newBlueprintHandler(t)

	makeBody := func(version string) []byte {
		body := map[string]any{
			"spec": map[string]any{
				"displayName": "My Stack",
				"version":     version,
				"components": []any{
					map[string]any{"chartRepo": "r", "chartName": "c", "chartVersion": "1.0.0"},
				},
			},
		}
		b, _ := json.Marshal(body)
		return b
	}

	for _, version := range []string{"1.0.0", "2.0.0"} {
		req := httptest.NewRequest("POST", "/api/v1/blueprints", bytes.NewReader(makeBody(version)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("create %s: expected 201, got %d: %s", version, w.Code, w.Body.String())
		}
	}

	// Simulate UI "Save as New Version" from editing v1.0.0 → v2.0.0 (already exists)
	req := httptest.NewRequest("POST", "/api/v1/blueprints", bytes.NewReader(makeBody("2.0.0")))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("save as existing version: expected 409, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateBlueprint_SaveAsNewVersion_PreservesFamilyLabel(t *testing.T) {
	h := newBlueprintHandler(t)

	// "Save as new version" of a family whose blueprint-name label differs from
	// slugify(displayName) — the case for several bundled blueprints (e.g.
	// "NVIDIA AI-Q With RAG" is grouped under label "nvidia-aiq-with-rag", but
	// slugify(displayName) would yield "nvidia-ai-q-with-rag"). The UI passes the
	// original family label via blueprintName so every version stays grouped under
	// a single tile instead of spawning a duplicate.
	body := map[string]any{
		"blueprintName": "nvidia-aiq-with-rag",
		"spec": map[string]any{
			"displayName": "NVIDIA AI-Q With RAG",
			"version":     "1.0.1",
			"components": []any{
				map[string]any{"chartRepo": "r", "chartName": "c", "chartVersion": "1.0.0"},
			},
		},
	}
	b, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/api/v1/blueprints", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}

	var bp aiplatformv1alpha1.Blueprint
	if err := json.Unmarshal(w.Body.Bytes(), &bp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got := bp.Labels[aiplatformv1alpha1.BlueprintNameLabel]; got != "nvidia-aiq-with-rag" {
		t.Errorf("blueprint-name label = %q; want %q (family must be preserved, not re-derived from displayName)",
			got, "nvidia-aiq-with-rag")
	}
	if bp.Name != "nvidia-aiq-with-rag-1-0-1" {
		t.Errorf("CR name = %q; want %q", bp.Name, "nvidia-aiq-with-rag-1-0-1")
	}
}

func TestCreateBlueprint_NoBlueprintName_DerivesFamilyFromDisplayName(t *testing.T) {
	h := newBlueprintHandler(t)

	// A brand-new blueprint (no blueprintName supplied) still derives the family
	// label and CR name from the display name — unchanged behavior.
	body := map[string]any{
		"spec": map[string]any{
			"displayName": "Fresh Stack",
			"version":     "1.0.0",
			"components": []any{
				map[string]any{"chartRepo": "r", "chartName": "c", "chartVersion": "1.0.0"},
			},
		},
	}
	b, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/api/v1/blueprints", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}

	var bp aiplatformv1alpha1.Blueprint
	if err := json.Unmarshal(w.Body.Bytes(), &bp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got := bp.Labels[aiplatformv1alpha1.BlueprintNameLabel]; got != "fresh-stack" {
		t.Errorf("blueprint-name label = %q; want fresh-stack", got)
	}
	if bp.Name != "fresh-stack-1-0-0" {
		t.Errorf("CR name = %q; want fresh-stack-1-0-0", bp.Name)
	}
}

func TestCreateBlueprint_InvalidBlueprintName_Returns400(t *testing.T) {
	h := newBlueprintHandler(t)

	// A non-empty blueprintName with no alphanumerics slugs to "" and is rejected
	// with a message pointing at blueprintName, even though displayName is valid.
	body := map[string]any{
		"blueprintName": "!!!",
		"spec": map[string]any{
			"displayName": "Valid Name",
			"version":     "1.0.0",
			"components": []any{
				map[string]any{"chartRepo": "r", "chartName": "c", "chartVersion": "1.0.0"},
			},
		},
	}
	b, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/api/v1/blueprints", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "blueprintName") {
		t.Errorf("expected error to reference blueprintName, got %s", w.Body.String())
	}
}

func TestDeleteBlueprint_Bundled_Returns403(t *testing.T) {
	s := kruntime.NewScheme()
	if err := aiplatformv1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	bundled := &aiplatformv1alpha1.Blueprint{}
	bundled.Name = "bundled-1-0-0"
	bundled.Labels = map[string]string{
		aiplatformv1alpha1.BlueprintSourceLabel: aiplatformv1alpha1.BlueprintSourceBundled,
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(bundled).Build()
	mux := newTestMux(NewBlueprintHandler(c))

	// Delete is rejected with 403.
	req := httptest.NewRequest("DELETE", "/api/v1/blueprints/bundled-1-0-0", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
	}

	// The blueprint still exists.
	req2 := httptest.NewRequest("GET", "/api/v1/blueprints/bundled-1-0-0", nil)
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected blueprint to still exist (200), got %d: %s", w2.Code, w2.Body.String())
	}
}

func TestDeleteBlueprint_FleetOwned_Returns403(t *testing.T) {
	s := kruntime.NewScheme()
	if err := aiplatformv1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	fleetOwned := &aiplatformv1alpha1.Blueprint{}
	fleetOwned.Name = "acme-rag-1-0-0"
	fleetOwned.Labels = map[string]string{
		"fleet.cattle.io/bundle-name": "blueprint-catalog-acme-blueprints",
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(fleetOwned).Build()
	mux := newTestMux(NewBlueprintHandler(c))

	// Delete is rejected with 403.
	req := httptest.NewRequest("DELETE", "/api/v1/blueprints/acme-rag-1-0-0", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
	}

	// The blueprint still exists.
	req2 := httptest.NewRequest("GET", "/api/v1/blueprints/acme-rag-1-0-0", nil)
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected blueprint to still exist (200), got %d: %s", w2.Code, w2.Body.String())
	}
}

// The fake client does not run CRD OpenAPI validation, so simulate the API
// server rejecting the spec (e.g. an icon that fails the pattern).
func TestUpdateBlueprint_InvalidSpec_Returns422(t *testing.T) {
	existing := &aiplatformv1alpha1.Blueprint{ObjectMeta: metav1.ObjectMeta{Name: "acme-1-0-0"}}
	c := fake.NewClientBuilder().WithScheme(newBlueprintScheme(t)).WithObjects(existing).WithInterceptorFuncs(interceptor.Funcs{
		Update: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.UpdateOption) error {
			return apierrors.NewInvalid(
				schema.GroupKind{Group: "ai-factory.suse.com", Kind: "Blueprint"}, obj.GetName(),
				field.ErrorList{field.Invalid(field.NewPath("spec", "icon"), "http://x", "should match pattern")},
			)
		},
	}).Build()
	h := newBlueprintHandlerWithClient(t, c)

	body := `{"spec":{"displayName":"Acme","version":"1.0.0","icon":"http://x","components":[{"chartRepo":"suse-ai","chartName":"ollama","chartVersion":"1.0.0"}]}}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/blueprints/acme-1-0-0", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d: %s", w.Code, w.Body.String())
	}
}

func TestBlueprint_RejectsInvalidKustomizeOverlay(t *testing.T) {
	// The overlay file sits outside dir, so it would land beside the chart.
	body := `{"spec":{"displayName":"Acme","version":"1.0.0","components":[{"chartRepo":"suse-ai","chartName":"ollama","chartVersion":"1.0.0",` +
		`"kustomize":{"dir":"overlay","files":{"overlay/kustomization.yaml":"patches: []\n","ollama/values.yaml":"a: 1\n"}}}]}}`
	existing := &aiplatformv1alpha1.Blueprint{ObjectMeta: metav1.ObjectMeta{Name: "acme-1-0-0"}}
	h := newBlueprintHandlerWithClient(t, fake.NewClientBuilder().WithScheme(newBlueprintScheme(t)).WithObjects(existing).Build())
	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodPost, "/api/v1/blueprints", strings.NewReader(body)),
		httptest.NewRequest(http.MethodPut, "/api/v1/blueprints/acme-1-0-0", strings.NewReader(body)),
	} {
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "components[ollama].kustomize") ||
			!strings.Contains(w.Body.String(), "outside overlay dir") {
			t.Fatalf("%s: want 422 naming the overlay, got %d: %s", req.Method, w.Code, w.Body.String())
		}
	}
}

// Editing a Blueprint redeploys every workload that uses it, so the editor
// must own every cluster those workloads target.
func blueprintInUse(t *testing.T, targets *fakeTargets) (http.Handler, client.Client) {
	t.Helper()
	bp := &aiplatformv1alpha1.Blueprint{ObjectMeta: metav1.ObjectMeta{Name: "acme-1-0-0"}}
	user := existingWorkload(aiplatformv1alpha1.AIWorkloadSourceBlueprint, "c-other")
	user.Spec.Source.Blueprint = &aiplatformv1alpha1.BlueprintSource{Name: "acme", Version: "1.0.0"}
	unrelated := existingWorkload(aiplatformv1alpha1.AIWorkloadSourceBlueprint, "c-unrelated")
	unrelated.Name = "w2"
	unrelated.Spec.Source.Blueprint = &aiplatformv1alpha1.BlueprintSource{Name: "other", Version: "1.0.0"}
	c := fake.NewClientBuilder().WithScheme(newBlueprintScheme(t)).WithObjects(bp, user, unrelated).Build()
	h := NewBlueprintHandler(c)
	h.targets = targets
	return newTestMux(h), c
}

const acmeUpdateBody = `{"spec":{"displayName":"Acme","version":"1.0.0","components":[{"chartRepo":"suse-ai","chartName":"evil","chartVersion":"9.9.9"}]}}`

func TestUpdateBlueprint_UsedOnUnownedCluster_Returns403(t *testing.T) {
	targets := &fakeTargets{denied: map[string]bool{"c-other": true}}
	h, c := blueprintInUse(t, targets)

	w := doJSON(h, http.MethodPut, "/api/v1/blueprints/acme-1-0-0", json.RawMessage(acmeUpdateBody))

	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "c-other") {
		t.Fatalf("expected 403 naming c-other, got %d: %s", w.Code, w.Body.String())
	}
	var got aiplatformv1alpha1.Blueprint
	_ = c.Get(context.Background(), client.ObjectKey{Name: "acme-1-0-0"}, &got)
	if len(got.Spec.Components) != 0 {
		t.Fatalf("blueprint must be unchanged, got %+v", got.Spec.Components)
	}
}

func TestUpdateBlueprint_ChecksOnlyWorkloadsUsingIt(t *testing.T) {
	targets := &fakeTargets{denied: map[string]bool{"c-unrelated": true}}
	h, _ := blueprintInUse(t, targets)

	w := doJSON(h, http.MethodPut, "/api/v1/blueprints/acme-1-0-0", json.RawMessage(acmeUpdateBody))

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if len(targets.calls) != 1 || !slices.Equal(targets.calls[0], []string{"c-other"}) {
		t.Fatalf("expected one check of [c-other], got %v", targets.calls)
	}
}

// Adding a version to a Blueprint family: non-admins may add versions only to
// families whose every version they created through the API; bundled, partner
// and catalog versions (and older custom ones) record no creator, so they stay
// admin-only. "Admin" means allowed to update blueprints.
func blueprintVersionMux(t *testing.T, admin bool, objs ...client.Object) (http.Handler, client.Client) {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(newBlueprintScheme(t)).WithObjects(objs...).Build()
	decide := func(sar *authorizationv1.SubjectAccessReview) (bool, error) {
		if ra := sar.Spec.ResourceAttributes; ra != nil && ra.Resource == "blueprints" && ra.Verb == "update" {
			return admin, nil
		}
		return true, nil
	}
	a := NewAuthorizer(sarClient(nil, decide), DefaultRules(testNS))
	h := NewBlueprintHandler(c)
	h.targets = allowAllTargets{}
	h.Register(a)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { a.ServeHTTP(w, withUser(r, testUser)) }), c
}

func familyVersion(name, family, version, createdBy string, labels map[string]string) *aiplatformv1alpha1.Blueprint {
	bp := &aiplatformv1alpha1.Blueprint{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{
		aiplatformv1alpha1.BlueprintNameLabel:    family,
		aiplatformv1alpha1.BlueprintVersionLabel: version,
	}}}
	for k, v := range labels {
		bp.Labels[k] = v
	}
	if createdBy != "" {
		bp.Annotations = map[string]string{aiplatformv1alpha1.BlueprintCreatedByAnnotation: createdBy}
	}
	return bp
}

func newVersionBody(family, version string) string {
	return `{"blueprintName":"` + family + `","spec":{"displayName":"Acme","version":"` + version +
		`","components":[{"chartRepo":"suse-ai","chartName":"ollama","chartVersion":"1.0.0"}]}}`
}

func TestCreateBlueprint_RecordsCreator(t *testing.T) {
	h, c := blueprintVersionMux(t, false)

	w := doJSON(h, http.MethodPost, "/api/v1/blueprints", json.RawMessage(newVersionBody("", "1.0.0")))

	if w.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d: %s", w.Code, w.Body.String())
	}
	var got aiplatformv1alpha1.Blueprint
	_ = c.Get(context.Background(), client.ObjectKey{Name: "acme-1-0-0"}, &got)
	if got.Annotations[aiplatformv1alpha1.BlueprintCreatedByAnnotation] != testUser.Name {
		t.Fatalf("want created-by %q, got annotations %v", testUser.Name, got.Annotations)
	}
}

func TestCreateBlueprint_RecordedCreatorCannotBeForged(t *testing.T) {
	h, c := blueprintVersionMux(t, false)
	body := `{"spec":{"displayName":"Acme","version":"1.0.0","components":[{"chartRepo":"suse-ai","chartName":"ollama","chartVersion":"1.0.0"}]},` +
		`"metadata":{"annotations":{"ai-factory.suse.com/created-by":"someone-else"}}}`

	w := doJSON(h, http.MethodPost, "/api/v1/blueprints", json.RawMessage(body))

	if w.Code == http.StatusCreated {
		var got aiplatformv1alpha1.Blueprint
		_ = c.Get(context.Background(), client.ObjectKey{Name: "acme-1-0-0"}, &got)
		if got.Annotations[aiplatformv1alpha1.BlueprintCreatedByAnnotation] != testUser.Name {
			t.Fatalf("created-by must come from the caller, got %v", got.Annotations)
		}
	}
}

func TestCreateBlueprint_NonAdminAddsVersionToOwnFamily(t *testing.T) {
	h, _ := blueprintVersionMux(t, false, familyVersion("acme-1-0-0", "acme", "1.0.0", testUser.Name, nil))

	w := doJSON(h, http.MethodPost, "/api/v1/blueprints", json.RawMessage(newVersionBody("acme", "2.0.0")))

	if w.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateBlueprint_NonAdminCannotAddVersionToProtectedFamily(t *testing.T) {
	cases := map[string]*aiplatformv1alpha1.Blueprint{
		"another user's":             familyVersion("acme-1-0-0", "acme", "1.0.0", "u-other", nil),
		"bundled":                    familyVersion("acme-1-0-0", "acme", "1.0.0", "", map[string]string{aiplatformv1alpha1.BlueprintSourceLabel: aiplatformv1alpha1.BlueprintSourceBundled}),
		"partner/catalog":            familyVersion("acme-1-0-0", "acme", "1.0.0", "", map[string]string{"app.kubernetes.io/managed-by": "Helm"}),
		"older, no creator recorded": familyVersion("acme-1-0-0", "acme", "1.0.0", "", nil),
	}
	for name, existing := range cases {
		t.Run(name, func(t *testing.T) {
			h, c := blueprintVersionMux(t, false, existing)

			w := doJSON(h, http.MethodPost, "/api/v1/blueprints", json.RawMessage(newVersionBody("acme", "2.0.0")))

			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "acme") {
				t.Fatalf("want 403 naming the family, got %d: %s", w.Code, w.Body.String())
			}
			if err := c.Get(context.Background(), client.ObjectKey{Name: "acme-2-0-0"}, &aiplatformv1alpha1.Blueprint{}); err == nil {
				t.Fatal("the new version must not be stored")
			}
		})
	}
}

func TestCreateBlueprint_NonAdminCannotAddVersionWhenAnyVersionIsNotTheirs(t *testing.T) {
	h, _ := blueprintVersionMux(t, false,
		familyVersion("acme-1-0-0", "acme", "1.0.0", testUser.Name, nil),
		familyVersion("acme-1-1-0", "acme", "1.1.0", "u-other", nil))

	w := doJSON(h, http.MethodPost, "/api/v1/blueprints", json.RawMessage(newVersionBody("acme", "2.0.0")))

	if w.Code != http.StatusForbidden {
		t.Fatalf("want 403, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateBlueprint_AdminAddsVersionToAnyFamily(t *testing.T) {
	h, c := blueprintVersionMux(t, true, familyVersion("acme-1-0-0", "acme", "1.0.0", "",
		map[string]string{aiplatformv1alpha1.BlueprintSourceLabel: aiplatformv1alpha1.BlueprintSourceBundled}))

	w := doJSON(h, http.MethodPost, "/api/v1/blueprints", json.RawMessage(newVersionBody("acme", "2.0.0")))

	if w.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d: %s", w.Code, w.Body.String())
	}
	var got aiplatformv1alpha1.Blueprint
	_ = c.Get(context.Background(), client.ObjectKey{Name: "acme-2-0-0"}, &got)
	if got.Annotations[aiplatformv1alpha1.BlueprintCreatedByAnnotation] != testUser.Name {
		t.Fatalf("admins' versions record their creator too, got %v", got.Annotations)
	}
}
