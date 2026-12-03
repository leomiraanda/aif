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

package v1alpha1

// LocalClusterID is the Rancher cluster ID of the cluster Rancher runs on.
const LocalClusterID = "local"

// EffectiveTargetClusters returns the clusters a workload with these
// targetClusters actually deploys to: no targets, or an empty ID, mean the
// local cluster. The operator's deploy path and the API's target-ownership
// check both use it, so they can't disagree about where a workload lands.
// The input is not modified.
func EffectiveTargetClusters(ids []string) []string {
	if len(ids) == 0 {
		return []string{LocalClusterID}
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		if id == "" {
			id = LocalClusterID
		}
		out[i] = id
	}
	return out
}
