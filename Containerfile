# One image for every node. Build: podman build -t localhost/resilient-hospital:dev .
FROM docker.io/library/golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Pure Go, no C: one static program.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/hospital ./cmd/hospital \
 && mkdir -p /out/data

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/hospital /hospital
# The data folder belongs to the unprivileged user, so a new volume does too.
COPY --from=build --chown=65532:65532 /out/data /var/lib/hospital
USER 65532:65532
EXPOSE 8080 8443
ENTRYPOINT ["/hospital"]
