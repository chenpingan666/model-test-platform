FROM golang:1.23-bookworm AS build

WORKDIR /src
COPY server/go.mod server/go.sum* ./
RUN go mod download

COPY server/ ./
ARG TARGET=api
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/${TARGET} ./cmd/${TARGET}

FROM gcr.io/distroless/static-debian12:nonroot

ARG TARGET=api
WORKDIR /app
COPY --from=build /out/${TARGET} /app/app
USER nonroot:nonroot
ENTRYPOINT ["/app/app"]
