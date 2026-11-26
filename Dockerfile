# syntax=docker/dockerfile:1

FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/support-qa ./cmd/support-qa

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/support-qa /support-qa
COPY data /data
WORKDIR /
ENV SUPPORT_QA_LOG_FORMAT=json
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/support-qa"]
