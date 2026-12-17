#!/bin/sh
# Waits for the cluster, then creates the broken app for question 2.
set -eu

wait_for() {
  what="$1"
  shift
  i=0
  until "$@" >/dev/null 2>&1; do
    i=$((i + 1))
    if [ "$i" -ge 90 ]; then
      echo "timed out waiting for ${what}" >&2
      exit 1
    fi
    sleep 1
  done
}

if [ -d /cluster ]; then
  # Docker: the cluster is in another container.
  wait_for "the cluster's settings" test -s /cluster/kubeconfig.yaml
  sed 's|https://127.0.0.1:6443|https://cluster:6443|' /cluster/kubeconfig.yaml > ~/.kube/config
  chmod 600 ~/.kube/config
else
  # minikube: the driver has already set up kubectl.
  printf '%s\n' 'alias k=kubectl' "PS1='\\u@workstation:\\w\\$ '" >> ~/.bashrc
fi

wait_for "the node" sh -c 'kubectl get nodes --no-headers | grep -qw Ready'
wait_for "the DNS service" kubectl -n kube-system get deployment coredns
kubectl -n kube-system rollout status deployment/coredns --timeout=120s
wait_for "the default service account" kubectl -n default get serviceaccount default

# The image name and the Service's selector are wrong on purpose.
kubectl apply -f - <<'YAML'
apiVersion: v1
kind: Namespace
metadata:
  name: shop
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: orders
  namespace: shop
spec:
  replicas: 1
  selector:
    matchLabels:
      app: orders
  template:
    metadata:
      labels:
        app: orders
    spec:
      containers:
        - name: orders
          image: nginx:1.31.11-alpin
          ports:
            - containerPort: 80
---
apiVersion: v1
kind: Service
metadata:
  name: orders
  namespace: shop
spec:
  selector:
    app: order
  ports:
    - port: 80
      targetPort: 80
YAML
wait_for "the shop's service account" kubectl -n shop get serviceaccount default
