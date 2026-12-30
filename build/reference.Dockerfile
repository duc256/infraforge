# Trusted reference services. The base image is pinned by digest.
FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/catalog-api ./cmd/load-balancer

FROM scratch AS catalog-api
COPY --from=build /out/catalog-api /service
USER 65532:65532
ENTRYPOINT ["/service"]

FROM scratch AS load-balancer
COPY --from=build /out/load-balancer /service
USER 65532:65532
ENTRYPOINT ["/service"]
