{{/*
AIF persona ClusterRole/GlobalRole rules, defined once and shared by the
plain ClusterRole templates (aif-{viewer,editor,admin}-role.yaml) and the
Rancher GlobalRole templates (aif-persona-globalroles.yaml), so the two
representations of each tier can never drift apart.

Resource/verb vocabulary matches operator/internal/api/authz.go's
DefaultRules exactly: resources settings, blueprints, blueprintcatalogs,
aiworkloads, group ai-factory.suse.com.
*/}}

{{- define "aif-operator.aifViewerRules" -}}
- apiGroups:
    - ai-factory.suse.com
  resources:
    - aiworkloads
    - blueprints
    - blueprintcatalogs
    - settings
  verbs:
    - get
    - list
    - watch
{{- end }}

{{- /*
Editors run the full workload lifecycle, but only create Blueprints: a
published Blueprint version is immutable for them (Edit saves a new version,
which is a create). Changing or deleting an existing version re-renders or
breaks every workload pinned to it, possibly other teams', so that stays with
admins (and a future Catalog Administrator tier).
*/}}
{{- define "aif-operator.aifEditorRules" -}}
{{ include "aif-operator.aifViewerRules" . }}
- apiGroups:
    - ai-factory.suse.com
  resources:
    - aiworkloads
  verbs:
    - create
    - update
    - patch
    - delete
- apiGroups:
    - ai-factory.suse.com
  resources:
    - blueprints
  verbs:
    - create
{{- end }}

{{- define "aif-operator.aifAdminRules" -}}
- apiGroups:
    - ai-factory.suse.com
  resources:
    - "*"
  verbs:
    - "*"
{{- end }}

{{/*
Minimal local-cluster grants the extension's own UI still needs, embedded in
the GlobalRoles only (rbac.personas.embedLocalAccess). Kept in their own
partials so they can be dropped in one place as each need moves behind the
operator.
  - get Cluster "local": the UI runs on Rancher's global route ("_"), so the
    shell no longer loads the local cluster, but it still calls Rancher's
    /k8s/clusters/local proxy (access reviews, ClusterRepos, HelmOps, the
    aif-ui-config ConfigMap), which Rancher gates on this. It does not allow
    deploying to local: the operator checks update on the Cluster for that.
  - read ClusterRepos: the Apps catalog lists repos and reads their index.
*/}}
{{- define "aif-operator.aifLocalAccessRules" -}}
- apiGroups:
    - management.cattle.io
  resources:
    - clusters
  resourceNames:
    - local
  verbs:
    - get
- apiGroups:
    - catalog.cattle.io
  resources:
    - clusterrepos
  verbs:
    - get
    - list
    - watch
{{- end }}

{{/*
namespacedRules entry for the aif-ui-config ConfigMap (operator namespace and
static-catalog flag). The UI falls back to defaults when it can't read it.
*/}}
{{- define "aif-operator.aifLocalAccessNamespacedRules" -}}
cattle-ui-plugin-system:
  - apiGroups: [""]
    resources: ["configmaps"]
    resourceNames: ["aif-ui-config"]
    verbs: ["get"]
{{- end }}

{{/*
Fleet workspace write for FleetBundle installs (editor and admin): the browser
creates HelmOps and their chart-auth Secrets in the workspace namespace.
Rancher applies these to every workspace except fleet-local, so FleetBundle
to the local cluster stays Rancher-admin only.
*/}}
{{- define "aif-operator.aifFleetWorkspacePermissions" -}}
resourceRules:
  - apiGroups: [fleet.cattle.io]
    resources: [helmops]
    verbs: [get, list, watch, create, update, patch, delete]
  - apiGroups: [""]
    resources: [secrets]
    verbs: [get, list, create, update, patch]
workspaceVerbs: [get]
{{- end }}
