# syntax=docker/dockerfile:1.7
# Federation runs goatbuilder federate from the core host, so the image carries
# what an operator's machine would: goatbuilder (built from the release tag,
# plus any patches of ours), Ansible
# with its collections, the AWS SSM plugin, git, ssh and the docker client.
#
#   ./build.sh   (versions the app after goatbuilder: 0.9.0-<commit>)

FROM golang:1.26-trixie AS app
ARG VERSION=dev
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /out/federation ./cmd/federation

FROM rust:1-trixie AS goatbuilder
ARG GOATCORE_TAG=goatbuilder/v0.18.10
ARG GOATCORE_COMMIT=ae444a34b827be32a15ebf2232aec16965a64fa5
COPY third_party/goatcore/patches /patches
RUN git clone -q --depth 1 --branch "$GOATCORE_TAG" https://github.com/USAREUR-AF/goatcore.git /gc \
    && cd /gc && [ "$(git rev-parse HEAD)" = "$GOATCORE_COMMIT" ] \
    && for p in /patches/*.patch; do [ -e "$p" ] || continue; git apply --verbose "$p" || exit 1; done \
    && cd crates && cargo build --release --locked -p goatbuilder \
    && install -D target/release/goatbuilder /out/goatbuilder

FROM docker:29-cli AS dockercli

FROM debian:trixie-slim
ARG TARGETARCH
RUN apt-get update && apt-get install -y --no-install-recommends \
      bash ca-certificates curl git openssh-client openssl jq iputils-ping socat \
      python3 python3-venv python3-pip tini \
    && rm -rf /var/lib/apt/lists/*
# Ansible and the Python the peering plays and scripts use, in one venv.
RUN python3 -m venv /opt/ansible \
    && /opt/ansible/bin/pip install --no-cache-dir \
         "ansible-core==2.20.*" boto3 botocore cryptography pyyaml jmespath netaddr \
    && /opt/ansible/bin/ansible-galaxy collection install -p /opt/ansible/collections \
         amazon.aws community.aws ansible.posix community.crypto community.docker community.general
# The SSM plugin for the forwarder (ansible_connection=amazon.aws.aws_ssm).
RUN arch=$([ "$TARGETARCH" = arm64 ] && echo arm64 || echo 64bit) \
    && curl -fsSL -o /tmp/ssm.deb "https://s3.amazonaws.com/session-manager-downloads/plugin/latest/ubuntu_${arch}/session-manager-plugin.deb" \
    && dpkg -i /tmp/ssm.deb && rm /tmp/ssm.deb
COPY --from=dockercli /usr/local/bin/docker /usr/local/bin/docker
# Preflight requires compose (the edge role deploys with `docker compose`).
COPY --from=dockercli /usr/local/libexec/docker/cli-plugins/docker-compose /usr/libexec/docker/cli-plugins/docker-compose
# goatbuilder federate does the federation. Built from goatcore's release tag
# (the commit is pinned) with any patches in third_party/goatcore/patches:
# fixes found federating that are not in a release yet (none with 0.18.10).
COPY --from=goatbuilder /out/goatbuilder /usr/local/bin/goatbuilder
RUN goatbuilder --version
COPY --from=app /out/federation /app/federation

ENV PATH=/opt/ansible/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    ANSIBLE_COLLECTIONS_PATH=/opt/ansible/collections \
    FED_SECRETS=/run/secrets/federation \
    PYTHONDONTWRITEBYTECODE=1
RUN groupadd --system --gid 65532 federation \
    && useradd --system --uid 65532 --gid 65532 --home-dir /var/lib/federation/home --shell /bin/bash federation
USER 65532
EXPOSE 8090
ENTRYPOINT ["/usr/bin/tini", "--", "/app/federation", "-config", "/etc/federation/config.json", "-listen", ":8090", "-state", "/var/lib/federation"]
