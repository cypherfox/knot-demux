{{- define "knot-demux.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else if contains .Chart.Name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "knot-demux.selectorLabels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "knot-demux.labels" -}}
{{ include "knot-demux.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/* Not empty if the chart creates a Secret of its own. */}}
{{- define "knot-demux.ownSecret" -}}
{{- if or (not .Values.database.existingSecretName) (not .Values.encryption.existingSecretName) (not .Values.knot.existingSecretName) (and .Values.oidc.clientSecret (not .Values.oidc.existingSecretName)) -}}
true
{{- end -}}
{{- end -}}
