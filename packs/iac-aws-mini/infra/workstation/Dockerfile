FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS base

RUN apk add --no-cache aws-cli bash bash-completion coreutils curl jq less nano socat

# The AWS provider, where OpenTofu and Terraform both look for it, so that the lab works offline.
RUN version=6.75.0 \
  && case "$(uname -m)" in \
       x86_64) arch=amd64; sum=6b59582cebdf72fbd59bb5d857c2e6c9e1621d3e6aac0ebd74ec86616de80c6a ;; \
       aarch64) arch=arm64; sum=928abd221fddebbe04b4a0f7ac65649b67cd56c4a4a49f941aa79103612f53a1 ;; \
     esac \
  && curl -fsSL -o /tmp/provider.zip "https://releases.hashicorp.com/terraform-provider-aws/${version}/terraform-provider-aws_${version}_linux_${arch}.zip" \
  && echo "$sum  /tmp/provider.zip" | sha256sum -c - \
  && dir="/opt/providers/registry.opentofu.org/hashicorp/aws/${version}/linux_${arch}" \
  && mkdir -p "$dir" \
  && unzip -q /tmp/provider.zip -d "$dir" \
  && rm /tmp/provider.zip \
  && mkdir -p "/opt/providers/registry.terraform.io/hashicorp/aws/${version}" \
  && ln -s "$dir" "/opt/providers/registry.terraform.io/hashicorp/aws/${version}/linux_${arch}"

COPY tool.tfrc /etc/tool.tfrc
COPY bashrc /root/.bashrc

# Every AWS tool on this machine talks to the emulator. Its keys are new for each lab.
ENV TF_CLI_CONFIG_FILE=/etc/tool.tfrc \
    AWS_ENDPOINT_URL=https://127.0.0.1:9297 \
    AWS_ENDPOINT_URL_S3_CONTROL=http://localhost:9298 \
    AWS_SHARED_CREDENTIALS_FILE=/etc/aws-emulator/9297/emulator_credentials \
    AWS_CA_BUNDLE=/etc/aws-emulator/9297/ca.pem \
    AWS_EC2_METADATA_DISABLED=true \
    AWS_REGION=us-east-1 \
    AWS_PAGER=

COPY workspace /workspace
WORKDIR /workspace

# S3 Control requests go to a name that the emulator's certificate doesn't cover, 000000000000.localhost.
# This passes them on, so that nobody has to turn certificate checks off.
CMD ["socat", "TCP-LISTEN:9298,bind=127.0.0.1,fork,reuseaddr", "OPENSSL:127.0.0.1:9297,cafile=/etc/aws-emulator/9297/ca.pem,openssl-commonname=127.0.0.1"]

FROM base AS terraform
RUN version=1.17.3 \
  && case "$(uname -m)" in \
       x86_64) arch=amd64; sum=c020da3e2b9e6ab1484119034bfe4233aa2b1669fc10e2455edded020ccd0510 ;; \
       aarch64) arch=arm64; sum=f776c79bfd8ab9c2ddef36a2a2c27b8b44f9cd0ab56f7e6ce1e39e5884a985db ;; \
     esac \
  && curl -fsSL -o /tmp/tool.zip "https://releases.hashicorp.com/terraform/${version}/terraform_${version}_linux_${arch}.zip" \
  && echo "$sum  /tmp/tool.zip" | sha256sum -c - \
  && unzip -q /tmp/tool.zip terraform -d /usr/local/bin \
  && rm /tmp/tool.zip

FROM base AS tofu
COPY --from=ghcr.io/opentofu/opentofu:1.13.12-minimal@sha256:7fdf6e0597409a68306ea86a5d7866c38b63331007f75d44d5b50325790cf0a3 /usr/local/bin/tofu /usr/local/bin/tofu
