# Keep in sync with go.mod. CI passes it with --build-arg GO_VERSION=...
ARG GO_VERSION=1.27.4
FROM docker.io/library/golang:${GO_VERSION} AS build
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
# Copy only source code by name, so a stray local file can never end up in the
# image. The dev server isn't built.
COPY cmd/secret-santa ./cmd/secret-santa
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags='-s -w' -o /bin/secret-santa ./cmd/secret-santa

FROM scratch
COPY --from=build /bin/secret-santa /bin/secret-santa
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/bin/secret-santa"]
