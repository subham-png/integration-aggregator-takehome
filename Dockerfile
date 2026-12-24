FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod ./
COPY cmd/ cmd/
COPY internal/ internal/
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/aggregator ./cmd/smoke

# Used only by scripts/smoke.sh.
FROM gcr.io/distroless/static-debian12:nonroot AS smoke
COPY --from=build /out/smoke /smoke
ENTRYPOINT ["/smoke"]

# Last, so it is what a plain `docker build` produces.
FROM gcr.io/distroless/static-debian12:nonroot AS service
COPY --from=build /out/aggregator /aggregator
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/aggregator"]
