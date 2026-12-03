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
	"fmt"
	"strings"

	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apiserver/pkg/authentication/user"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The API checks, for the caller, update on the Rancher Cluster object of
// every deploy target. Keep in sync with
// charts/aif-operator/templates/rbac/manager-role.yaml.
// +kubebuilder:rbac:groups=authorization.k8s.io,resources=subjectaccessreviews,verbs=create

// ErrTargetForbidden is wrapped by CheckTargets when the caller may not deploy
// to one or more target clusters.
var ErrTargetForbidden = errors.New("target cluster forbidden")

// ClusterTargetChecker decides whether a caller may deploy to clusters.
type ClusterTargetChecker interface {
	// CheckTargets returns nil when u may deploy to every cluster in
	// clusterIDs, an error wrapping ErrTargetForbidden that lists the denied
	// clusters, or another error when the check itself could not be made.
	CheckTargets(ctx context.Context, u user.Info, clusterIDs []string) error
}

// NewSARTargetChecker returns a ClusterTargetChecker that authorizes each
// target with a SubjectAccessReview for update on
// management.cattle.io/clusters/<id> in the local cluster. Rancher grants
// that verb to Cluster Owners (and admins), not to Cluster Members, which
// mirrors who may install apps on a cluster in Rancher. The operator needs no
// access to the downstream clusters themselves.
func NewSARTargetChecker(c client.Client) ClusterTargetChecker {
	return &sarTargetChecker{client: c}
}

type sarTargetChecker struct {
	client client.Client
}

func (s *sarTargetChecker) CheckTargets(ctx context.Context, u user.Info, clusterIDs []string) error {
	seen := map[string]bool{}
	var denied []string
	for _, id := range clusterIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true

		sar := newSubjectAccessReview(u, &authorizationv1.ResourceAttributes{
			Group:    "management.cattle.io",
			Version:  "v3",
			Resource: "clusters",
			Verb:     "update",
			Name:     id,
		})
		if err := s.client.Create(ctx, sar); err != nil {
			return fmt.Errorf("authorize target cluster %q: %w", id, err)
		}
		if !sar.Status.Allowed {
			denied = append(denied, id)
		}
	}
	if len(denied) > 0 {
		return fmt.Errorf("%w: deploying to a cluster requires Cluster Owner on it; denied: %s",
			ErrTargetForbidden, strings.Join(denied, ", "))
	}
	return nil
}
