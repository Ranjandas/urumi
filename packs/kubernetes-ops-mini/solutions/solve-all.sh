#!/usr/bin/env sh
set -eu

on_workstation() {
  if [ -n "${URUMI_OUTPUT_NODE_HOST:-}" ]; then
    ssh -i "$URUMI_OUTPUT_NODE_SSH_KEY" -p "$URUMI_OUTPUT_NODE_PORT" -o IdentitiesOnly=yes -o LogLevel=ERROR \
      -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null "$URUMI_OUTPUT_NODE_USER@$URUMI_OUTPUT_NODE_HOST" "$@"
  else
    docker compose -p "${URUMI_OUTPUT_COMPOSE_PROJECT:?no lab was given}" -f infra/docker-compose.yaml exec -T workstation "$@"
  fi
}

on_workstation bash -eu <<'EOF'
kubectl config set-context --current --namespace=shop
image=nginx:1.31.11-alpine

# 1. Run a web server with three copies
kubectl create deployment web --image="$image" --replicas=3
kubectl expose deployment web --port=80

# 2. Repair the orders app
kubectl set image deployment/orders orders="$image"
kubectl patch service orders -p '{"spec":{"selector":{"app":"orders"}}}'

# 3. Give the report app its settings
kubectl create configmap report-settings --from-literal=REPORT_REGION=kochi
kubectl create secret generic report-login --from-literal=REPORT_PASSWORD=monsoon-42
kubectl create deployment report --image="$image"
kubectl set env deployment/report --from=configmap/report-settings
kubectl set env deployment/report --from=secret/report-login

# 4. Limit what the dashboard can do
kubectl create serviceaccount dashboard
kubectl create role pod-viewer --verb=get,list,watch --resource=pods
kubectl create rolebinding dashboard-pod-viewer --role=pod-viewer --serviceaccount=shop:dashboard

for app in web orders report; do
  kubectl rollout status "deployment/$app" --timeout=180s
done
EOF
