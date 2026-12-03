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

import (
	"slices"
	"testing"
)

func TestEffectiveTargetClusters(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"nil means local", nil, []string{"local"}},
		{"empty means local", []string{}, []string{"local"}},
		{"empty ID means local", []string{""}, []string{"local"}},
		{"mixed", []string{"c-1", "", "c-2"}, []string{"c-1", "local", "c-2"}},
		{"unchanged", []string{"c-1", "local"}, []string{"c-1", "local"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := slices.Clone(tc.in)
			got := EffectiveTargetClusters(in)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("EffectiveTargetClusters(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if !slices.Equal(in, tc.in) {
				t.Fatalf("input was modified: %q", in)
			}
		})
	}
}
