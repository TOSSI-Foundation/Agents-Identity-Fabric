{{/*
SPDX-FileCopyrightText: 2026 TOSSI Foundation
SPDX-License-Identifier: Apache-2.0

Shared pieces of the Agent Identity Fabric chart.
*/}}

{{/* labels of one component: tossi.labels (list "orderer" $) */}}
{{- define "tossi.labels" -}}
app: {{ index . 0 }}
app.kubernetes.io/name: {{ index . 0 }}
app.kubernetes.io/part-of: tossi-aif
app.kubernetes.io/instance: {{ (index . 1).Release.Name }}
{{- end }}

{{- define "tossi.selector" -}}
app: {{ index . 0 }}
app.kubernetes.io/instance: {{ (index . 1).Release.Name }}
{{- end }}

{{/*
The one server every pod runs on (values: node, its Kubernetes node name): they share its data folder, three use its
network, and the host-side tools reach them on localhost. Empty: no pin (a one-node cluster).
*/}}
{{- define "tossi.nodeSelector" -}}
{{- with .Values.node }}
nodeSelector: {kubernetes.io/hostname: {{ . | quote }}}
{{- end }}
{{- end }}
{{/* the data folder on the server, as a volume named data */}}
{{- define "tossi.dataVolume" -}}
- name: data
  hostPath: {path: {{ .Values.data_dir }}, type: DirectoryOrCreate}
{{- end }}

{{/*
An init container that waits for a file the setup Job writes in the data folder's artifacts/:
  .crypto-done    the identities and the genesis block exist (the orderer and the peers start)
  .network-ready  the channel and the chaincodes are committed (the applications start)
tossi.waitFor (list $ ".crypto-done")
*/}}
{{- define "tossi.waitFor" -}}
{{- $ := index . 0 }}
- name: wait-setup
  image: {{ $.Values.images.ca }}
  imagePullPolicy: {{ $.Values.images.pull_policy }}
  command: ["sh", "-c", "until [ -e /data/artifacts/{{ index . 1 }} ]; do echo waiting for the fabric-setup job; sleep 3; done"]
  volumeMounts:
    - {name: data, mountPath: /data, readOnly: true}
{{- end }}

{{/* TCP probes on one port: tossi.tcpProbes 7051 */}}
{{- define "tossi.tcpProbes" -}}
startupProbe: {tcpSocket: {port: {{ . }}}, periodSeconds: 5, failureThreshold: 120}
readinessProbe: {tcpSocket: {port: {{ . }}}, periodSeconds: 10, failureThreshold: 3}
livenessProbe: {tcpSocket: {port: {{ . }}}, periodSeconds: 10, failureThreshold: 6}
{{- end }}
