FROM debian:13.8-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0

RUN apt-get update \
  && apt-get install -y --no-install-recommends cron curl iproute2 less nano nginx-light procps vim-tiny \
  && rm -rf /var/lib/apt/lists/*

COPY setup.sh /tmp/setup.sh
RUN sh /tmp/setup.sh && rm /tmp/setup.sh

WORKDIR /root
CMD ["sleep", "infinity"]
