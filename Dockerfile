# syntax=docker/dockerfile:1

FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/support-qa ./cmd/server

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/support-qa /support-qa
# The dashboard with the published results, which are built into it. Run it
# with --entrypoint /server and PORT set.
COPY --from=build /out/server /server
COPY data /data
WORKDIR /
ENV SUPPORT_QA_LOG_FORMAT=json
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/support-qa"]
