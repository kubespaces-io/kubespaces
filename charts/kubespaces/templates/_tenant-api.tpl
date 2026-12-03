{{/* Resolve tenant API settings once for the operator and NOTES; legacy keys win when set. */}}
{{- define "kubespaces.tenantApi.config" -}}
{{- $net := .Values.networking | default dict -}}
{{- $netGateway := $net.apiGateway | default dict -}}
{{- $ta := .Values.operator.tenantApi | default dict -}}
{{- $gateway := $ta.gateway | default dict -}}
{{- dict
  "domain" (default $net.domain $ta.domain)
  "gatewayName" (default $netGateway.name $gateway.name)
  "gatewayNamespace" (default $netGateway.namespace $gateway.namespace)
  "gatewaySection" (default $netGateway.sectionName $gateway.sectionName)
  "externalDnsTarget" (default $net.externalDnsTarget $ta.externalDnsTarget)
  | toYaml -}}
{{- end -}}
