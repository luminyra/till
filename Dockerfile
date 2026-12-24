# Build from the Luminyra workspace root, so that till compiles against the
# local libraries listed in go.work rather than published releases:
#
#	make image
#	docker build -f till/Dockerfile ..        (from the till directory)
#
# The stripe-fake target builds cmd/stripe-fake instead, a fake of Stripe for
# local platforms, china-fake cmd/china-fake, a fake of Alipay and WeChat Pay,
# and appstore-fake cmd/appstore-fake, a fake of the App Store, both for
# development and test platforms; none is ever for production:
#
#	docker build -f till/Dockerfile --target stripe-fake ..
#	docker build -f till/Dockerfile --target china-fake ..
#	docker build -f till/Dockerfile --target appstore-fake ..
#
# Dockerfile.dockerignore keeps the rest of the workspace out of the context.
FROM golang:1.27.5-trixie@sha256:0927a69e8e51ee2a7c8a9eebd81faf0dc9b363f3192a7e84f8c9b41635565f3c AS build

ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY}
ENV CGO_ENABLED=0

WORKDIR /src
COPY . .
# Drop the go.work entries whose module is not in the build context, such as
# the private berth: a module of go.work that requires another one by version
# makes Go fetch that version's go.mod, which needs access to its repository.
RUN go work edit $(awk '$1 ~ /^[.][/]/ { print $1 }' go.work | while read -r dir; do [ -f "$dir/go.mod" ] || printf ' -dropuse=%s' "$dir"; done)
WORKDIR /src/till
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -o /out/till ./cmd/till

FROM build AS build-fake
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -o /out/stripe-fake ./cmd/stripe-fake && \
    go build -trimpath -o /out/china-fake ./cmd/china-fake && \
    go build -trimpath -o /out/appstore-fake ./cmd/appstore-fake

# Not Stripe: a fake for local development only.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS stripe-fake

COPY --from=build-fake /out/stripe-fake /stripe-fake
USER 65532:65532
EXPOSE 12111/tcp
ENTRYPOINT ["/stripe-fake"]

# Not Alipay or WeChat Pay: a fake for development and test platforms only.
# Mount a volume at /home/nonroot/china-fake to keep its keys, and the
# till.toml it writes, across restarts.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS china-fake

COPY --from=build-fake /out/china-fake /china-fake
USER 65532:65532
EXPOSE 12112/tcp
ENTRYPOINT ["/china-fake", "-keys-dir", "/home/nonroot/china-fake"]

# Not the App Store: a fake for development and test platforms only. Mount a
# volume at /home/nonroot/appstore-fake to keep its keys, and the till.toml it
# writes, across restarts.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS appstore-fake

COPY --from=build-fake /out/appstore-fake /appstore-fake
USER 65532:65532
EXPOSE 12113/tcp
ENTRYPOINT ["/appstore-fake", "-keys-dir", "/home/nonroot/appstore-fake"]

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS till

COPY --from=build /out/till /till
USER 65532:65532
EXPOSE 8080/tcp 8081/tcp 9090/tcp 9100/tcp
ENTRYPOINT ["/till"]
CMD ["-config", "/etc/till/till.toml"]
