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
# The published results, so the image can serve the dashboard without a
# database: serve -evaluations /reports/evaluations-v1.jsonl
COPY reports/evaluations-v1.jsonl /reports/evaluations-v1.jsonl
WORKDIR /
ENV SUPPORT_QA_LOG_FORMAT=json
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/support-qa"]
