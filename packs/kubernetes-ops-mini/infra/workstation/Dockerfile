FROM rancher/k3s:v1.37.4-k3s1@sha256:df13d70f3ae9f8b4fc60516ef6c78d6f7da7367e41016611ed9a7f2e9b804f9a AS k3s

FROM debian:13.8-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0

RUN apt-get update \
  && apt-get install -y --no-install-recommends bash-completion ca-certificates curl jq less nano vim-tiny \
  && rm -rf /var/lib/apt/lists/*

# The k3s program is kubectl when it is called by that name.
COPY --from=k3s /bin/k3s /usr/local/bin/kubectl

RUN mkdir -p /root/.kube /workspace \
  && kubectl completion bash > /etc/bash_completion.d/kubectl \
  && printf '%s\n' '. /usr/share/bash-completion/bash_completion' 'alias k=kubectl' 'complete -o default -F __start_kubectl k' >> /root/.bashrc

WORKDIR /workspace
CMD ["sleep", "infinity"]
