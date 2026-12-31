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
	"bufio"
	"context"
	stderrors "errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	sigsyaml "sigs.k8s.io/yaml"

	aiplatformv1alpha1 "github.com/SUSE/aif-operator/api/v1alpha1"
)

// unlabelledClaim reports whether obj, a HelmOp or Bundle without an owner
// label, is the workload's, and why not otherwise.
type unlabelledClaim func(obj *unstructured.Unstructured) (bool, string)

// isAppGitOps reports whether w is an App workload with the GitOps strategy.
// The AIF UI publishes its HelmOp file, without an owner label, before the
// workload exists; the operator never renders it.
func isAppGitOps(w *aiplatformv1alpha1.AIWorkload) bool {
	return w.Spec.Source.SourceType == aiplatformv1alpha1.AIWorkloadSourceApp &&
		w.Spec.Source.App != nil &&
		w.Spec.DeployStrategy == aiplatformv1alpha1.AIWorkloadDeployGitOps
}

// appGitOpsMayClaimUnlabelled reports whether obj, an unlabelled HelmOp
// published for (or deployed by the GitRepo from) an App GitOps workload's
// file, is w's: its name is one of w's fleetBundleNames, and appHelmOpMatches.
// Unlike ownsOrMayAdoptHelmOp it does not require a name the UI derives:
// syncSpecFromHelmOp copies a namespace edited in git into
// spec.targetNamespace, after which the derived name no longer matches.
func appGitOpsMayClaimUnlabelled(w *aiplatformv1alpha1.AIWorkload, obj *unstructured.Unstructured, want helmChartSource) (bool, string) {
	if !isAppGitOps(w) || !slices.Contains(w.Spec.FleetBundleNames, obj.GetName()) {
		return false, fmt.Sprintf("it has no owner label and its name is not one of this App GitOps workload's fleetBundleNames %v",
			w.Spec.FleetBundleNames)
	}
	return appHelmOpMatches(w, obj, want)
}

// unlabelledClaimFor returns how w may claim an unlabelled object it publishes
// or reads: appGitOpsMayClaimUnlabelled for App GitOps workloads (the chart
// source resolved from the ClusterRepo once, on first use), else
// blueprintMayClaimUnlabelled.
func (r *AIWorkloadReconciler) unlabelledClaimFor(ctx context.Context, w *aiplatformv1alpha1.AIWorkload) unlabelledClaim {
	if !isAppGitOps(w) {
		return func(obj *unstructured.Unstructured) (bool, string) { return blueprintMayClaimUnlabelled(w, obj) }
	}
	var (
		want     helmChartSource
		wantErr  error
		resolved bool
	)
	return func(obj *unstructured.Unstructured) (bool, string) {
		if !resolved {
			want, wantErr = r.appChartSource(ctx, w)
			resolved = true
		}
		if wantErr != nil {
			return false, fmt.Sprintf("it has no owner label and the workload's chart source cannot be resolved to check it (%v)", wantErr)
		}
		return appGitOpsMayClaimUnlabelled(w, obj, want)
	}
}

// gitOpsObjectOwned reports whether obj is w's: labelled with w's UID, or
// unlabelled and claimed by claim; and why not otherwise.
func gitOpsObjectOwned(w *aiplatformv1alpha1.AIWorkload, obj *unstructured.Unstructured, claim unlabelledClaim) (bool, string) {
	switch owner := obj.GetLabels()[workloadUIDLabel]; owner {
	case string(w.UID):
		return true, ""
	case "":
		return claim(obj)
	default:
		return false, fmt.Sprintf("it is owned by workload %s", owner)
	}
}

// checkGitFileOwnership returns nil when content, the current
// workloads/<bundleName>.yaml in the shared GitOps repository, is w's to
// action ("delete" or "overwrite"): every document is a HelmOp or Bundle named
// bundleName that gitOpsObjectOwned accepts. Otherwise it returns a
// helmOpOwnershipError. spec.fleetBundleNames is user input and derived names
// collide across namespaces, so a name alone proves nothing: removing or
// rewriting another workload's file makes Fleet uninstall or take over its
// release.
func checkGitFileOwnership(w *aiplatformv1alpha1.AIWorkload, action, bundleName, content string, claim unlabelledClaim) error {
	refuse := func(why string) error {
		return &helmOpOwnershipError{msg: fmt.Sprintf("refusing to %s %s for workload %s/%s (%s): %s",
			action, gitOpsFilePath(bundleName), w.Namespace, w.Name, w.UID, why)}
	}
	docs, err := decodeGitOpsDocuments(content)
	if err != nil {
		return refuse(fmt.Sprintf("it cannot be parsed (%v), so it cannot be shown to be this workload's", err))
	}
	for _, obj := range docs {
		if (obj.GetKind() != "HelmOp" && obj.GetKind() != "Bundle") || obj.GetName() != bundleName {
			return refuse(fmt.Sprintf("it holds %s %s/%s, which the operator never publishes in that file",
				obj.GetKind(), obj.GetNamespace(), obj.GetName()))
		}
		if ok, why := gitOpsObjectOwned(w, obj, claim); !ok {
			return refuse(fmt.Sprintf("its %s %s/%s is not this workload's: %s", obj.GetKind(), obj.GetNamespace(), obj.GetName(), why))
		}
	}
	return nil
}

// decodeGitOpsDocuments returns the objects in a published file: JSON
// documents joined by "\n---\n" as the operator and the AIF UI write them, or
// YAML an admin wrote. Empty documents are skipped.
func decodeGitOpsDocuments(content string) ([]*unstructured.Unstructured, error) {
	reader := utilyaml.NewYAMLReader(bufio.NewReader(strings.NewReader(content)))
	var out []*unstructured.Unstructured
	for {
		doc, err := reader.Read()
		if stderrors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(string(doc)) == "" {
			continue
		}
		obj := map[string]any{}
		if err := sigsyaml.Unmarshal(doc, &obj); err != nil {
			return nil, err
		}
		if len(obj) == 0 {
			continue
		}
		out = append(out, &unstructured.Unstructured{Object: obj})
	}
}