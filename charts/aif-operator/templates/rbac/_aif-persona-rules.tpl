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

{{- define "aif-operator.aifEditorRules" -}}
{{ include "aif-operator.aifViewerRules" . }}
- apiGroups:
    - ai-factory.suse.com
  resources:
    - aiworkloads
    - blueprints
  verbs:
    - create
    - update
    - patch
    - delete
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
Minimal local-cluster grants the extension's own UI needs, embedded in the
GlobalRoles only (rbac.personas.embedLocalAccess). Without them a user also
needs Cluster Member (or higher) on local. Kept in their own partials so they
can be dropped in one place.
  - get Cluster "local": the Rancher shell loads the cluster context first.
  - read ClusterRepos: the Apps catalog lists repos and reads their index.
Same idea as Rancher's own project-member role, which grants get on
clusters/local without making anyone a Cluster Member.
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
