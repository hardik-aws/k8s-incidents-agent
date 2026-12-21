# Copyright 2026 Google LLC
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     https://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Build stage
FROM golang:1.27-alpine AS builder

WORKDIR /app

# Copy go mod files
COPY go.mod go.sum* ./

# Download dependencies, retrying so a dropped module proxy connection doesn't
# fail the image build
RUN go mod download || (sleep 10 && go mod download) || (sleep 20 && go mod download)

# Copy source code
COPY *.go ./
COPY app/ ./app/
COPY internal/ ./internal/
COPY sessions/ ./sessions/

# Build the binary
RUN CGO_ENABLED=0 GOOS=linux go build -o /agent .

# kubectl: every investigation tool shells out to it, and the distroless runtime has none.
# The checksum file published next to the binary is verified before the binary is used.
FROM alpine:3.25 AS kubectl
ARG KUBECTL_VERSION=v1.38.0
ARG TARGETARCH=amd64
RUN wget -q -O /kubectl "https://dl.k8s.io/release/${KUBECTL_VERSION}/bin/linux/${TARGETARCH}/kubectl" \
 && wget -q -O /kubectl.sha256 "https://dl.k8s.io/release/${KUBECTL_VERSION}/bin/linux/${TARGETARCH}/kubectl.sha256" \
 && echo "$(cat /kubectl.sha256)  /kubectl" | sha256sum -c - \
 && chmod 0755 /kubectl

# Runtime stage
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

COPY --from=builder /agent /agent
COPY --from=kubectl /kubectl /usr/local/bin/kubectl

# kubectl needs credentials for the target cluster. Provide a kubeconfig at this path (secret mount,
# or a kubeconfig whose exec/auth plugin is available in the image). Without it every tool call fails
# with a kubectl error, which the agent reports as "cluster unreachable".
ENV KUBECONFIG=/etc/k8s-agent/kubeconfig

ARG COMMIT_SHA=""
ENV COMMIT_SHA=${COMMIT_SHA}

ARG AGENT_VERSION=0.0.0
ENV AGENT_VERSION=${AGENT_VERSION}

EXPOSE 8080

# The api launcher is mounted with `-path_prefix /` to serve the app at root, instead of under `/api`.
# appinfo already defaults to `/`, so it needs no explicit flag.
# The web launcher binds 127.0.0.1 by default, which traffic into the container cannot reach.
# Include extra agentengine launcher for compatibility with playground.
# For Agent Runtime port must be exactly 8080.
ENTRYPOINT ["/agent", "web", "--host", "0.0.0.0", "--port", "8080", "agentengine", "api", "-path_prefix", "/", "a2a", "appinfo"]
