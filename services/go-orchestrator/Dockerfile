FROM golang:1.23-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

FROM alpine:3.21

RUN apk add --no-cache ca-certificates wget \
    && addgroup -S vietsales \
    && adduser -S vietsales -G vietsales

WORKDIR /app
COPY --from=builder /out/server /app/server
RUN chown -R vietsales:vietsales /app

USER vietsales

EXPOSE 8080
ENTRYPOINT ["/app/server"]
