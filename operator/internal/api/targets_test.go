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
	"context"
	"errors"
	"strings"
	"testing"

	authorizationv1 "k8s.io/api/authorization/v1"
)

func TestCheckTargets_AllAllowed(t *testing.T) {
	var seen []*authorizationv1.SubjectAccessReview
	c := NewSARTargetChecker(sarClient(&seen, func(*authorizationv1.SubjectAccessReview) (bool, error) { return true, nil }))

	if err := c.CheckTargets(context.Background(), testUser, []string{"c-a", "c-b"}); err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
	if len(seen) != 2 {
		t.Fatalf("expected 2 SARs, got %d", len(seen))
	}
	for i, want := range []string{"c-a", "c-b"} {
		a := seen[i].Spec.ResourceAttributes
		if a.Group != "management.cattle.io" || a.Resource != "clusters" || a.Verb != "update" || a.Name != want {
			t.Errorf("SAR %d: unexpected attributes %+v", i, a)
		}
		if seen[i].Spec.User != testUser.Name {
			t.Errorf("SAR %d: user %q, want %q", i, seen[i].Spec.User, testUser.Name)
		}
	}
}

func TestCheckTargets_DeniedListed(t *testing.T) {
	c := NewSARTargetChecker(sarClient(nil, func(s *authorizationv1.SubjectAccessReview) (bool, error) {
		return s.Spec.ResourceAttributes.Name != "c-b", nil
	}))

	err := c.CheckTargets(context.Background(), testUser, []string{"c-a", "c-b"})
	if !errors.Is(err, ErrTargetForbidden) {
		t.Fatalf("expected ErrTargetForbidden, got %v", err)
	}
	if !strings.Contains(err.Error(), "c-b") || strings.Contains(err.Error(), "c-a") {
		t.Errorf("error should name only the denied cluster, got %q", err.Error())
	}
}

func TestCheckTargets_Deduplicates(t *testing.T) {
	var seen []*authorizationv1.SubjectAccessReview
	c := NewSARTargetChecker(sarClient(&seen, func(*authorizationv1.SubjectAccessReview) (bool, error) { return false, nil }))

	err := c.CheckTargets(context.Background(), testUser, []string{"c-a", "c-a", "local"})
	if len(seen) != 2 {
		t.Fatalf("expected 2 SARs for 2 unique clusters, got %d", len(seen))
	}
	if strings.Count(err.Error(), "c-a") != 1 {
		t.Errorf("denied cluster should be listed once, got %q", err.Error())
	}
}

func TestCheckTargets_Empty(t *testing.T) {
	var seen []*authorizationv1.SubjectAccessReview
	c := NewSARTargetChecker(sarClient(&seen, func(*authorizationv1.SubjectAccessReview) (bool, error) { return false, nil }))

	if err := c.CheckTargets(context.Background(), testUser, nil); err != nil {
		t.Fatalf("expected nil for no targets, got %v", err)
	}
	if len(seen) != 0 {
		t.Fatalf("expected no SARs, got %d", len(seen))
	}
}

func TestCheckTargets_SARErrorIsNotForbidden(t *testing.T) {
	c := NewSARTargetChecker(sarClient(nil, func(*authorizationv1.SubjectAccessReview) (bool, error) {
		return false, errors.New("apiserver unavailable")
	}))

	err := c.CheckTargets(context.Background(), testUser, []string{"c-a"})
	if err == nil || errors.Is(err, ErrTargetForbidden) {
		t.Fatalf("expected a non-forbidden error, got %v", err)
	}
}
